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

package invocation

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	hessian "github.com/apache/dubbo-go-hessian2"
	javaexception "github.com/apache/dubbo-go-hessian2/java_exception"

	"dubbo.apache.org/dubbo-go/v3/client"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	_ "dubbo.apache.org/dubbo-go/v3/imports"
	dubbohessian "dubbo.apache.org/dubbo-go/v3/protocol/dubbo/hessian2"
	tri "dubbo.apache.org/dubbo-go/v3/protocol/triple/triple_protocol"
	"dubbo.apache.org/dubbo-go/v3/registry"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/clients"
)

type Outcome string

const (
	NotExecuted    Outcome = "not-executed"
	UnknownOutcome Outcome = "unknown-outcome"
	RemoteError    Outcome = "remote-error"
)

var errNoProvider = errors.New("no provider available")

var referenceInitPermit = make(chan struct{}, 1)

type CallError struct {
	Outcome  Outcome
	Protocol string
	Cause    error
}

func (e *CallError) Error() string {
	return fmt.Sprintf("%s %s: %v", e.Protocol, e.Outcome, e.Cause)
}

func (e *CallError) Unwrap() error { return e.Cause }

// Client caches one registry-backed reference for each mesh, registry,
// registration mode, service identity and selected wire protocol.
type Client struct {
	mu   sync.RWMutex
	refs map[referenceKey]*reference
}

type referenceKey struct {
	mesh, registryID, registryURL, configCenter, mode, service, group, version, protocol string
	platform                                                                             discovery.PlatformNacos
	zkAuth                                                                               bool
}

func (key referenceKey) registryScope() string {
	// Interface subscriptions can share a naming client across services.
	// Application metadata subscriptions belong to a single reference.
	if key.mode == constant.RegistryTypeInterface {
		key.service, key.group, key.version = "", "", ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%#v", key))))
}

type reference struct {
	service *hessianService
	options *client.ReferenceOptions
}

// hessianService keeps the SDK-generated Invoke function, without exposing
// transport details to callers.
type hessianService struct {
	invoke func(context.Context, string, []string, []hessian.Object) (any, error)
}

func NewClient() *Client {
	return &Client{refs: make(map[referenceKey]*reference)}
}

// Call performs exactly one SDK generic invocation. Mode selects how providers
// are discovered for the SDK directory and router.
func (c *Client) Call(
	ctx context.Context,
	mesh string,
	config *discovery.Config,
	mode string,
	operation *meshproto.MCPOperation,
	args []any,
	timeout time.Duration,
) (any, error) {
	protocol := ""
	if operation != nil {
		protocol = operation.Protocol
	}
	reject := func(err error) (any, error) {
		return nil, &CallError{Outcome: NotExecuted, Protocol: protocol, Cause: err}
	}
	if ctx == nil || config == nil || operation == nil || mesh == "" ||
		config.ID == "" || operation.ServiceName == "" || operation.MethodName == "" {
		return reject(errors.New("mesh, discovery and operation are required"))
	}
	if config.Type != discovery.Zookeeper && config.Type != discovery.Nacos2 {
		return reject(fmt.Errorf("unsupported discovery type %q", config.Type))
	}
	if mode != constant.RegistryTypeService && mode != constant.RegistryTypeInterface {
		return reject(fmt.Errorf("unsupported registry mode %q", mode))
	}
	if protocol != constant.DubboProtocol && protocol != constant.TriProtocol {
		return reject(fmt.Errorf("unsupported protocol %q", protocol))
	}
	if len(args) != len(operation.ParameterTypes) || timeout <= 0 {
		return reject(errors.New("arguments and positive timeout are required"))
	}
	if err := ctx.Err(); err != nil {
		return reject(err)
	}
	key := referenceKey{
		mesh: mesh, registryID: config.ID, registryURL: config.Address.Registry,
		mode: mode, service: operation.ServiceName, group: operation.Group,
		version: operation.Version, protocol: protocol, zkAuth: config.Properties.ZookeeperAuth,
	}
	if config.Type == discovery.Nacos2 && mode == constant.RegistryTypeService && config.Address.ConfigCenter != config.Address.Registry {
		key.configCenter = config.Address.ConfigCenter
	}
	if platform := config.Properties.PlatformNacos; platform != nil {
		key.platform = *platform
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ref, err := c.getReference(callCtx, key, config)
	if err != nil {
		return reject(err)
	}
	if ref.options == nil {
		return reject(errUnsafeGovernance)
	}
	if _, ok := ref.options.GetInvoker().(*safeInvoker); !ok {
		return reject(errUnsafeGovernance)
	}

	var dispatch atomic.Uint32
	callCtx = context.WithValue(callCtx, dispatchStateKey{}, &dispatch)
	callTimedOut := func() (any, error) {
		if dispatch.CompareAndSwap(awaitingDispatch, dispatchCanceled) {
			return reject(callCtx.Err())
		}
		return nil, &CallError{Outcome: UnknownOutcome, Protocol: protocol, Cause: callCtx.Err()}
	}
	params := make([]hessian.Object, len(args))
	for i, arg := range args {
		params[i] = arg
	}
	type reply struct {
		value any
		err   error
	}
	completed := make(chan reply, 1)
	go func() {
		var result reply
		defer func() {
			// The request handler cannot recover a panic on this goroutine.
			// Keep dispatch state so a late failure is never safe to retry.
			if recover() != nil {
				result.err = errors.New("MCP registry invocation panicked")
			}
			completed <- result
		}()
		result.value, result.err = ref.service.invoke(callCtx, operation.MethodName, wireParameterTypes(operation.ParameterTypes), params)
	}()
	var response reply
	select {
	case response = <-completed:
	case <-callCtx.Done():
		return callTimedOut()
	}
	value, err := response.value, response.err
	if callCtx.Err() != nil {
		return callTimedOut()
	}
	if err == nil {
		return providerResult(protocol, value)
	}
	if dispatch.Load() != dispatchStarted || errors.Is(err, errUnsafeGovernance) || errors.Is(err, errNoProvider) {
		return reject(err)
	}
	var tripleError *tri.Error
	if protocol == constant.DubboProtocol && isDubboRemoteError(err) ||
		protocol == constant.TriProtocol && tri.IsWireError(err) &&
			errors.As(err, &tripleError) &&
			tripleError.Code() != tri.CodeDeadlineExceeded &&
			tripleError.Code() != tri.CodeCanceled &&
			tripleError.Code() != tri.CodeUnavailable {
		return nil, &CallError{Outcome: RemoteError, Protocol: protocol, Cause: err}
	}
	// Once Invoke starts, transport failures and deadlines can follow a
	// successful provider execution. Never retry or claim they did not run.
	return nil, &CallError{Outcome: UnknownOutcome, Protocol: protocol, Cause: err}
}

// Java resolves $invoke against erased parameter types. Keep generic arguments
// in the published contract for overload checks, schemas and value conversion.
func wireParameterTypes(types []string) []string {
	wire := make([]string, len(types))
	for i, typ := range types {
		if start := strings.IndexByte(typ, '<'); start >= 0 {
			if end := strings.LastIndexByte(typ, '>'); end > start {
				typ = typ[:start] + typ[end+1:]
			}
		}
		wire[i] = typ
	}
	return wire
}

// Triple can deliver a Hessian exception in the result slot with a nil error.
// Only convert typed exceptions. Plain Java strings are valid business data.
func providerResult(protocol string, value any) (any, error) {
	switch value.(type) {
	case javaexception.Throwabler, *dubbohessian.GenericException, dubbohessian.GenericException:
		if exception, ok := dubbohessian.ToGenericException(value); ok {
			return nil, &CallError{Outcome: RemoteError, Protocol: protocol, Cause: exception}
		}
	}
	return value, nil
}

func isDubboRemoteError(err error) bool {
	for current := err; current != nil; current = errors.Unwrap(current) {
		if _, ok := dubbohessian.ToGenericException(current); ok {
			return true
		}
	}
	return false
}

func (c *Client) cachedReference(key referenceKey) *reference {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.refs[key]
}

func (c *Client) getReference(ctx context.Context, key referenceKey, config *discovery.Config) (*reference, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ref := c.cachedReference(key); ref != nil {
		return ref, nil
	}

	// The SDK has process-wide configuration. Only the caller that holds the
	// permit starts an initializer. Other cold callers can cancel their wait.
	select {
	case referenceInitPermit <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-referenceInitPermit
		return nil, err
	}
	if ref := c.cachedReference(key); ref != nil {
		<-referenceInitPermit
		return ref, nil
	}

	type initialization struct {
		ref *reference
		err error
	}
	done := make(chan initialization, 1)
	go func() {
		defer func() { <-referenceInitPermit }()
		// SDK startup is not context-aware. Let it finish and keep the
		// resulting reference if the request expires in the meantime.
		ref, err := newReference(key, config)
		if err == nil {
			c.mu.Lock()
			if c.refs == nil {
				c.refs = make(map[referenceKey]*reference)
			}
			c.refs[key] = ref
			c.mu.Unlock()
		}
		done <- initialization{ref: ref, err: err}
	}()
	select {
	case result := <-done:
		return result.ref, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func newReference(key referenceKey, config *discovery.Config) (_ *reference, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			// The SDK reports some reference initialization failures by panic.
			err = fmt.Errorf("initialize MCP registry reference: %v", recovered)
		}
	}()
	registryURL, err := url.Parse(config.Address.Registry)
	if err != nil || registryURL.Host == "" {
		return nil, fmt.Errorf("invalid discovery registry address")
	}
	if config.Type == discovery.Nacos2 && registryURL.Scheme != constant.NacosKey ||
		config.Type == discovery.Zookeeper && registryURL.Scheme != constant.ZookeeperKey {
		return nil, fmt.Errorf("discovery registry scheme does not match %s", config.Type)
	}
	registryOpts, err := registryOptions(registryURL, key)
	if err != nil {
		return nil, err
	}
	// A bare Nacos endpoint can use the SDK defaults. Prime scoped clients
	// for all other configurations without forwarding credentials to SDK logs.
	if config.Type == discovery.Nacos2 && (config.Properties.PlatformNacos != nil || registryURL.User != nil ||
		registryURL.RawQuery != "" || registryURL.Path != "" || key.configCenter != "") {
		release, err := prepareNacos(config, key)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	// NewInstance resets the process-wide logger while other clients are active.
	clientOpts := []client.ClientOption{
		func(o *client.ClientOptions) { o.Application.Name = "dubbo-admin-mcp" },
		client.WithClientNoCheck(),
		client.WithClientRegistry(registryOpts...),
	}
	if key.protocol == constant.TriProtocol {
		clientOpts = append(clientOpts, client.WithClientProtocolTriple())
	} else {
		clientOpts = append(clientOpts, client.WithClientProtocolDubbo())
	}
	cli, err := client.NewClient(clientOpts...)
	if err != nil {
		return nil, err
	}
	var options *client.ReferenceOptions
	svc, err := cli.NewGenericService(
		key.service,
		client.WithGroup(key.group),
		client.WithVersion(key.version),
		client.WithProtocol(key.protocol),
		client.WithCluster(safeClusterName),
		client.WithRetries(0),
		func(ref *client.ReferenceOptions) { options = ref },
	)
	if err != nil {
		return nil, err
	}
	return &reference{service: &hessianService{invoke: svc.Invoke}, options: options}, nil
}

func registryOptions(registryURL *url.URL, key referenceKey) ([]registry.Option, error) {
	scheme := registryURL.Scheme
	if scheme == constant.ZookeeperKey && key.zkAuth {
		scheme = zkDigestProtocol
	} else if key.mode == constant.RegistryTypeService {
		scheme = applicationRegistryProtocol
	} else if scheme == constant.NacosKey {
		scheme = nacosInterfaceProtocol
	}
	opts := []registry.Option{
		registry.WithAddress(scheme + "://" + registryURL.Host + registryURL.Path),
		// The MCP consumer does not publish metadata; the SDK otherwise
		// starts a separate metadata-report connection for every reference.
		registry.WithoutUseAsMetaReport(),
	}
	query := registryURL.Query()
	if registryURL.Scheme == constant.NacosKey {
		native, err := clients.NacosURL(registryURL.String())
		if err != nil {
			return nil, err
		}
		query = native.GetParams()
		for _, secret := range []string{constant.NacosUsername, constant.NacosPassword, constant.NacosAccessKey, constant.NacosSecretKey,
			"username", "password", "accesskey", "secretkey", constant.RegistryAccessKey, constant.RegistrySecretKey} {
			query.Del(secret)
		}
	}
	params := make(map[string]string)
	for key, values := range query {
		if len(values) > 0 && values[0] != "" {
			params[key] = values[0]
		}
	}
	queryValue := func(keys ...string) string {
		for _, key := range keys {
			if value := query.Get(key); value != "" {
				return value
			}
		}
		return ""
	}
	removeParams := func(keys ...string) {
		for _, key := range keys {
			delete(params, key)
		}
	}

	username := queryValue("username")
	password := queryValue("password")
	if registryURL.Scheme != constant.NacosKey && registryURL.User != nil {
		if username == "" {
			username = registryURL.User.Username()
		}
		if password == "" {
			password, _ = registryURL.User.Password()
		}
	}
	if username != "" {
		opts = append(opts, registry.WithUsername(username))
	}
	if password != "" {
		opts = append(opts, registry.WithPassword(password))
	}
	removeParams("username", "password")

	group := queryValue("group", constant.RegistryGroupKey)
	namespace := queryValue("namespace", constant.RegistryNamespaceKey)
	if registryURL.Scheme == constant.NacosKey {
		group = query.Get(constant.NacosGroupKey)
		namespace = query.Get(constant.NacosNamespaceID)
		removeParams(constant.NacosGroupKey, constant.NacosNamespaceID, platformNacosKey)
	}
	if key.platform.Group != "" {
		group, namespace = key.platform.Group, key.platform.Namespace
		params[platformNacosKey] = "true"
	}
	if group != "" {
		opts = append(opts, registry.WithGroup(group))
	}
	removeParams("group", constant.RegistryGroupKey)
	if scheme == applicationRegistryProtocol || scheme == nacosInterfaceProtocol || scheme == zkDigestProtocol {
		params[nativeRegistryNamespace] = namespace
		delete(params, applicationNativeProtocol)
		if key.mode == constant.RegistryTypeService {
			params[applicationNativeProtocol] = registryURL.Scheme
		}
		namespace = key.registryScope()
	}
	if scheme == constant.ZookeeperKey && key.mode == constant.RegistryTypeInterface {
		// ZooKeeper subscriptions share a listener by service key, which omits
		// the wire protocol. The SDK uses this field in its registry cache key;
		// ZooKeeper itself uses Group, leaving the node paths unchanged.
		namespace += "/dubbo-admin-mcp/" + url.PathEscape(key.mesh) + "/" + key.protocol
	}
	if namespace != "" {
		opts = append(opts, registry.WithNamespace(namespace))
	}
	removeParams("namespace", constant.RegistryNamespaceKey)

	if value := queryValue("timeout", constant.RegistryTimeoutKey); value != "" {
		timeout, err := time.ParseDuration(value)
		if err != nil {
			return nil, fmt.Errorf("invalid registry timeout %q: %w", value, err)
		}
		opts = append(opts, registry.WithTimeout(timeout))
	}
	removeParams("timeout", constant.RegistryTimeoutKey)
	if value := queryValue("ttl", constant.RegistryTTLKey); value != "" {
		ttl, err := time.ParseDuration(value)
		if err != nil {
			return nil, fmt.Errorf("invalid registry ttl %q: %w", value, err)
		}
		opts = append(opts, registry.WithTTL(ttl))
	}
	removeParams("ttl", constant.RegistryTTLKey)
	if value := queryValue("simplified", constant.RegistrySimplifiedKey); value != "" {
		simplified, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("invalid registry simplified flag %q: %w", value, err)
		}
		if simplified {
			opts = append(opts, registry.WithSimplified())
		}
	}
	removeParams("simplified", constant.RegistrySimplifiedKey)
	if value := queryValue("preferred", constant.PreferredKey); value != "" {
		preferred, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("invalid registry preferred flag %q: %w", value, err)
		}
		if preferred {
			opts = append(opts, registry.WithPreferred())
		}
	}
	removeParams("preferred", constant.PreferredKey)
	if value := queryValue("zone", constant.RegistryZoneKey); value != "" {
		opts = append(opts, registry.WithZone(value))
	}
	removeParams("zone", constant.RegistryZoneKey)
	if value := queryValue("weight", constant.WeightKey); value != "" {
		weight, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid registry weight %q: %w", value, err)
		}
		opts = append(opts, registry.WithWeight(weight))
	}
	removeParams("weight", constant.WeightKey)

	if value := queryValue("accesskey", constant.RegistryAccessKey); value != "" {
		params[constant.RegistryAccessKey] = value
	}
	if value := queryValue("secretkey", constant.RegistrySecretKey); value != "" {
		params[constant.RegistrySecretKey] = value
	}
	removeParams("accesskey", "secretkey")
	opts = append(opts, registry.WithRegisterInterface())
	if len(params) > 0 {
		opts = append(opts, registry.WithParams(params))
	}
	return opts, nil
}
