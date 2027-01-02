/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package dubbo

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	dubbogo "dubbo.apache.org/dubbo-go/v3"
	"dubbo.apache.org/dubbo-go/v3/client"
	dubboconstant "dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/filter/generic"
	_ "dubbo.apache.org/dubbo-go/v3/imports"
	protocolbase "dubbo.apache.org/dubbo-go/v3/protocol/base"
	"go.k6.io/k6/js/modules"
	"go.k6.io/k6/metrics"
)

const (
	metricRPCDuration  = "dubbo_rpc_duration"
	defaultAppName     = "dubbo-admin-k6-loadtest"
	defaultTimeoutMs   = 3000
	outcomeSuccess     = "success"
	outcomeTimeout     = "timeout"
	outcomeBizError    = "biz_error"
	outcomeRPCError    = "rpc_error"
	errorCodeTimeout   = "TIMEOUT"
	errorCodeBizError  = "BIZ_ERROR"
	errorCodeRPCError  = "RPC_ERROR"
	defaultRunPhase    = "measurement"
)

func init() {
	modules.Register("k6/x/dubbo", new(RootModule))
}

// RootModule is the global k6 module instance.
type RootModule struct{}

var (
	_ modules.Module   = &RootModule{}
	_ modules.Instance = &ModuleInstance{}
)

// NewModuleInstance creates a per-VU module instance.
func (*RootModule) NewModuleInstance(vu modules.VU) modules.Instance {
	mi := &ModuleInstance{
		vu: vu,
	}
	if initEnv := vu.InitEnv(); initEnv != nil && initEnv.Registry != nil {
		m, err := initEnv.Registry.NewMetric(metricRPCDuration, metrics.Trend, metrics.Time)
		if err == nil {
			mi.rpcDuration = m
		}
	}
	return mi
}

// ModuleInstance exposes the k6/x/dubbo JS exports to a VU.
type ModuleInstance struct {
	vu          modules.VU
	rpcDuration *metrics.Metric
}

// Exports returns the JS exports for k6/x/dubbo.
func (mi *ModuleInstance) Exports() modules.Exports {
	return modules.Exports{
		Default: mi,
		Named: map[string]any{
			"newClient": mi.NewClient,
		},
	}
}

// ClientConfig configures a pooled Dubbo generic client.
type ClientConfig struct {
	URL            string   `js:"url"`
	Protocol       string   `js:"protocol"`
	Serialization  string   `js:"serialization"`
	ServiceName    string   `js:"serviceName"`
	Group          string   `js:"group"`
	Version        string   `js:"version"`
	ParameterTypes []string `js:"parameterTypes"`
}

// InvokeOptions controls a single generic RPC invocation.
type InvokeOptions struct {
	TimeoutMs   int64             `js:"timeoutMs"`
	Attachments map[string]string `js:"attachments"`
	Phase       string            `js:"phase"`
}

// InvokeResult is returned to the k6 JS script after an invocation.
type InvokeResult struct {
	OK        bool    `js:"ok"`
	LatencyMs float64 `js:"latencyMs"`
	Outcome   string  `js:"outcome"`
	ErrorCode string  `js:"errorCode"`
	Error     string  `js:"error"`
}

// Client wraps a reusable Dubbo generic service client for a VU.
type Client struct {
	mi             *ModuleInstance
	cfg            ClientConfig
	genericService *generic.GenericService
}

var (
	poolMu     sync.Mutex
	clientPool = make(map[string]*generic.GenericService)
)

func getOrCreateGenericService(cfg ClientConfig) (*generic.GenericService, error) {
	protocol := strings.TrimSpace(cfg.Protocol)
	if protocol == "" {
		protocol = dubboconstant.DubboProtocol
	}
	serialization := strings.TrimSpace(cfg.Serialization)
	if serialization == "" {
		serialization = dubboconstant.Hessian2Serialization
	}
	targetURL := strings.TrimSpace(cfg.URL)
	if targetURL == "" {
		return nil, fmt.Errorf("dubbo client url is required")
	}
	serviceName := strings.TrimSpace(cfg.ServiceName)
	if serviceName == "" {
		return nil, fmt.Errorf("dubbo client serviceName is required")
	}

	poolKey := strings.Join([]string{targetURL, protocol, serialization, serviceName, cfg.Group, cfg.Version}, "|")

	poolMu.Lock()
	defer poolMu.Unlock()

	if existing, ok := clientPool[poolKey]; ok && existing != nil {
		return existing, nil
	}

	ins, err := dubbogo.NewInstance(dubbogo.WithName(defaultAppName))
	if err != nil {
		return nil, fmt.Errorf("create dubbo instance: %w", err)
	}

	clientOpts := []client.ClientOption{
		client.WithClientSerialization(serialization),
	}
	switch protocol {
	case dubboconstant.TriProtocol:
		clientOpts = append(clientOpts, client.WithClientProtocolTriple())
	case dubboconstant.DubboProtocol:
		clientOpts = append(clientOpts, client.WithClientProtocolDubbo())
	default:
		return nil, fmt.Errorf("unsupported protocol %q", protocol)
	}

	cli, err := ins.NewClient(clientOpts...)
	if err != nil {
		return nil, fmt.Errorf("create dubbo client: %w", err)
	}

	opts := loadTestReferenceOptions(targetURL, protocol, serialization, cfg.Group, cfg.Version)
	svc, err := cli.NewGenericService(serviceName, opts...)
	if err != nil {
		return nil, fmt.Errorf("create generic service: %w", err)
	}

	clientPool[poolKey] = svc
	return svc, nil
}

func loadTestReferenceOptions(targetURL, protocol, serialization, group, version string) []client.ReferenceOption {
	return []client.ReferenceOption{
		client.WithURL(targetURL),
		client.WithRetries(0),
		client.WithVersion(version),
		client.WithGroup(group),
		client.WithProtocol(protocol),
		client.WithSerialization(serialization),
	}
}

// NewClient initializes or reuses a Dubbo generic client.
func (mi *ModuleInstance) NewClient(cfg ClientConfig) (*Client, error) {
	svc, err := getOrCreateGenericService(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{
		mi:             mi,
		cfg:            cfg,
		genericService: svc,
	}, nil
}

// Invoke executes a single Dubbo generic RPC and emits a dubbo_rpc_duration metric point.
func (c *Client) Invoke(methodName string, argsJSON string, opts InvokeOptions) (*InvokeResult, error) {
	if c == nil || c.genericService == nil {
		return nil, fmt.Errorf("dubbo client is not initialized")
	}

	vuCtx := c.mi.vu.Context()
	if vuCtx == nil {
		vuCtx = context.Background()
	}
	if vuCtx.Err() != nil {
		return &InvokeResult{
			OK:        false,
			Outcome:   outcomeRPCError,
			ErrorCode: errorCodeRPCError,
			Error:     vuCtx.Err().Error(),
		}, nil
	}

	timeoutMs := opts.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultTimeoutMs
	}
	phase := strings.TrimSpace(opts.Phase)
	if phase == "" {
		phase = defaultRunPhase
	}

	hessianArgs, err := decodeArgsJSON(c.cfg.ParameterTypes, argsJSON)
	if err != nil {
		return nil, err
	}

	callCtx, cancel := context.WithTimeout(vuCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()

	if len(opts.Attachments) > 0 {
		attachments := make(map[string]any, len(opts.Attachments))
		for k, v := range opts.Attachments {
			attachments[k] = v
		}
		callCtx = context.WithValue(callCtx, dubboconstant.AttachmentKey, attachments)
	}

	startedAt := time.Now()
	_, invokeErr := c.genericService.Invoke(callCtx, methodName, c.cfg.ParameterTypes, hessianArgs)
	completedAt := time.Now().UTC()
	latencyMs := float64(completedAt.Sub(startedAt).Microseconds()) / 1000.0

	// If the VU context itself was canceled (graceful stop), avoid polluting measurement metrics with teardown cancellations.
	if invokeErr != nil && vuCtx.Err() != nil && errors.Is(invokeErr, context.Canceled) {
		return &InvokeResult{
			OK:        false,
			LatencyMs: latencyMs,
			Outcome:   outcomeRPCError,
			ErrorCode: "CANCELED",
			Error:     invokeErr.Error(),
		}, nil
	}

	outcome, errorCode := classifyError(invokeErr, callCtx.Err())
	errorMsg := formatErrorMessage(invokeErr)
	c.emitMetric(vuCtx, completedAt, latencyMs, phase, outcome, errorCode, errorMsg)

	res := &InvokeResult{
		OK:        invokeErr == nil,
		LatencyMs: latencyMs,
		Outcome:   outcome,
		ErrorCode: errorCode,
	}
	if invokeErr != nil {
		res.Error = invokeErr.Error()
	}
	return res, nil
}

func (c *Client) emitMetric(vuCtx context.Context, completedAt time.Time, latencyMs float64, phase, outcome, errorCode, errorMsg string) {
	if c.mi == nil || c.mi.rpcDuration == nil {
		return
	}
	state := c.mi.vu.State()
	if state == nil || state.Samples == nil {
		return
	}

	tagMap := map[string]string{
		"phase":   phase,
		"outcome": outcome,
	}
	if errorCode != "" {
		tagMap["error_code"] = errorCode
	}
	if errorMsg != "" {
		tagMap["error_msg"] = errorMsg
	}

	tags := state.Tags.GetCurrentValues().Tags.WithTagsFromMap(tagMap)
	metrics.PushIfNotDone(vuCtx, state.Samples, metrics.Sample{
		TimeSeries: metrics.TimeSeries{
			Metric: c.mi.rpcDuration,
			Tags:   tags,
		},
		Time:  completedAt,
		Value: latencyMs,
	})
}

func classifyError(invokeErr error, callCtxErr error) (string, string) {
	if invokeErr == nil {
		return outcomeSuccess, ""
	}
	if errors.Is(invokeErr, context.DeadlineExceeded) || errors.Is(callCtxErr, context.DeadlineExceeded) {
		return outcomeTimeout, errorCodeTimeout
	}
	var netErr net.Error
	if errors.As(invokeErr, &netErr) && netErr.Timeout() {
		return outcomeTimeout, errorCodeTimeout
	}
	msgLower := strings.ToLower(invokeErr.Error())
	if strings.Contains(msgLower, "timeout") || strings.Contains(msgLower, "deadline exceeded") {
		return outcomeTimeout, errorCodeTimeout
	}
	if errors.Is(invokeErr, protocolbase.ErrClientClosed) ||
		errors.Is(invokeErr, protocolbase.ErrDestroyedInvoker) ||
		errors.Is(invokeErr, protocolbase.ErrNoReply) ||
		strings.Contains(msgLower, "connection refused") ||
		strings.Contains(msgLower, "broken pipe") ||
		strings.Contains(msgLower, "eof") ||
		strings.Contains(msgLower, "dial tcp") ||
		strings.Contains(msgLower, "no such host") ||
		strings.Contains(msgLower, "transport") {
		return outcomeRPCError, errorCodeRPCError
	}
	return outcomeBizError, errorCodeBizError
}

const maxErrorMsgRunes = 200

func formatErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	normalized := strings.Join(strings.Fields(err.Error()), " ")
	runes := []rune(normalized)
	if len(runes) > maxErrorMsgRunes {
		return string(runes[:maxErrorMsgRunes-3]) + "..."
	}
	return normalized
}
