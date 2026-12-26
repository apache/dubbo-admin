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

package service

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dubbocommon "dubbo.apache.org/dubbo-go/v3/common"
	dubboconstant "dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	protocolbase "dubbo.apache.org/dubbo-go/v3/protocol/base"
	protocolresult "dubbo.apache.org/dubbo-go/v3/protocol/result"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
	"github.com/apache/dubbo-admin/pkg/core/store"
	memoryst "github.com/apache/dubbo-admin/pkg/store/memory"
)

func TestResolveGenericInvokeTimeout(t *testing.T) {
	invocation := genericInvocation{Timeout: 5 * time.Second}

	t.Run("uses remaining deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		deadline, _ := ctx.Deadline()
		before := ceilTimeoutToMillisecond(time.Until(deadline))
		got, err := resolveGenericInvokeTimeout(ctx, invocation)
		if err != nil || got <= 0 || got < time.Until(deadline) || got > before || got%time.Millisecond != 0 {
			t.Fatalf("expected remaining millisecond-aligned context timeout, got %v, %v", got, err)
		}
	})

	t.Run("rejects expired deadline", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		_, err := resolveGenericInvokeTimeout(ctx, invocation)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline exceeded, got %v", err)
		}
	})

	t.Run("rejects canceled context before deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cancel()
		_, err := resolveGenericInvokeTimeout(ctx, invocation)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context canceled, got %v", err)
		}
	})

	t.Run("uses shorter invocation timeout than context deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		got, err := resolveGenericInvokeTimeout(ctx, genericInvocation{Timeout: 2 * time.Second})
		if err != nil || got != 2*time.Second {
			t.Fatalf("expected shorter invocation timeout 2s, got %v, %v", got, err)
		}
	})

	t.Run("rounds sub-millisecond timeout up to 1ms", func(t *testing.T) {
		got, err := resolveGenericInvokeTimeout(context.Background(), genericInvocation{Timeout: 500 * time.Microsecond})
		if err != nil || got != time.Millisecond {
			t.Fatalf("expected 1ms, got %v, %v", got, err)
		}
	})

	t.Run("handles nil context", func(t *testing.T) {
		got, err := resolveGenericInvokeTimeout(nil, invocation)
		if err != nil || got != invocation.Timeout {
			t.Fatalf("expected invocation timeout %v, got %v, %v", invocation.Timeout, got, err)
		}
	})

	t.Run("uses request timeout without deadline", func(t *testing.T) {
		got, err := resolveGenericInvokeTimeout(context.Background(), invocation)
		if err != nil || got != invocation.Timeout {
			t.Fatalf("expected request timeout %v, got %v, %v", invocation.Timeout, got, err)
		}
	})
}

type genericInvokeRecordingInvoker struct {
	protocolbase.BaseInvoker
	recorder *genericInvokeReferenceRecorder
}

func (inv *genericInvokeRecordingInvoker) Invoke(_ context.Context, ivc protocolbase.Invocation) protocolresult.Result {
	inv.recorder.invoked.Add(1)
	copied := make(map[string]any, len(ivc.Attachments()))
	for k, v := range ivc.Attachments() {
		copied[k] = v
	}
	inv.recorder.mu.Lock()
	inv.recorder.invAttachments = copied
	inv.recorder.mu.Unlock()
	return &protocolresult.RPCResult{}
}

func (inv *genericInvokeRecordingInvoker) Destroy() {
	inv.BaseInvoker.Destroy()
	inv.recorder.destroyed.Add(1)
	inv.recorder.mu.Lock()
	ch := inv.recorder.destroyCh
	inv.recorder.destroyCh = nil
	inv.recorder.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

type genericInvokeReferenceRecorder struct {
	protocolbase.BaseProtocol
	mu             sync.Mutex
	url            *dubbocommon.URL
	invAttachments map[string]any
	referHook      func(*dubbocommon.URL)
	destroyCh      chan struct{}
	invoked        atomic.Int32
	destroyed      atomic.Int32
}

func (p *genericInvokeReferenceRecorder) Refer(url *dubbocommon.URL) protocolbase.Invoker {
	p.mu.Lock()
	p.url = url
	hook := p.referHook
	p.mu.Unlock()
	if hook != nil {
		hook(url)
	}
	return &genericInvokeRecordingInvoker{
		BaseInvoker: *protocolbase.NewBaseInvoker(url),
		recorder:    p,
	}
}

func (p *genericInvokeReferenceRecorder) recordedURL() *dubbocommon.URL {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.url
}

func (p *genericInvokeReferenceRecorder) recordedAttachments() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.invAttachments
}

func TestInvokeGenericServiceRPCReferenceTimeout(t *testing.T) {
	originalDubbo := extension.GetProtocol(dubboconstant.DubboProtocol)
	originalTriple := extension.GetProtocol(dubboconstant.TriProtocol)
	t.Cleanup(func() {
		extension.SetProtocol(dubboconstant.DubboProtocol, func() protocolbase.Protocol { return originalDubbo })
		extension.SetProtocol(dubboconstant.TriProtocol, func() protocolbase.Protocol { return originalTriple })
	})

	for _, timeout := range []time.Duration{100 * time.Millisecond, 5 * time.Second} {
		t.Run("dubbo/"+timeout.String(), func(t *testing.T) {
			recorder := &genericInvokeReferenceRecorder{}
			extension.SetProtocol(dubboconstant.DubboProtocol, func() protocolbase.Protocol { return recorder })

			_, err := invokeGenericServiceRPC(context.Background(), genericInvocation{
				URL:           "dubbo://127.0.0.1:20880",
				Protocol:      dubboconstant.DubboProtocol,
				Serialization: dubboconstant.Hessian2Serialization,
				ServiceName:   "example.Calculator",
				MethodName:    "delay",
				Timeout:       timeout,
			})
			if err != nil {
				t.Fatalf("invoke generic service: %v", err)
			}
			url := recorder.recordedURL()
			if url == nil {
				t.Fatal("expected a Dubbo reference URL")
			}
			if got := url.GetParam(dubboconstant.TimeoutKey, ""); got != timeout.String() {
				t.Fatalf("expected reference timeout %v, got %q", timeout, got)
			}
			if got := url.GetParam(dubboconstant.ClusterKey, ""); got != dubboconstant.ClusterKeyFailfast {
				t.Fatalf("expected failfast cluster, got %q", got)
			}
		})
	}

	t.Run("dubbo/context-deadline", func(t *testing.T) {
		recorder := &genericInvokeReferenceRecorder{}
		extension.SetProtocol(dubboconstant.DubboProtocol, func() protocolbase.Protocol { return recorder })

		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_, err := invokeGenericServiceRPC(ctx, genericInvocation{
			URL:           "dubbo://127.0.0.1:20880",
			Protocol:      dubboconstant.DubboProtocol,
			Serialization: dubboconstant.Hessian2Serialization,
			ServiceName:   "example.Calculator",
			MethodName:    "delay",
			Timeout:       5 * time.Second,
		})
		if err != nil {
			t.Fatalf("invoke generic service: %v", err)
		}
		url := recorder.recordedURL()
		if url == nil {
			t.Fatal("expected a Dubbo reference URL")
		}
		rawTimeout := url.GetParam(dubboconstant.TimeoutKey, "")
		parsed, err := time.ParseDuration(rawTimeout)
		if err != nil || parsed <= 0 || parsed > 200*time.Millisecond || parsed%time.Millisecond != 0 {
			t.Fatalf("expected millisecond-aligned timeout in (0, 200ms], got %q (%v)", rawTimeout, err)
		}
	})

	t.Run("dubbo/expired-context-skips-refer", func(t *testing.T) {
		recorder := &genericInvokeReferenceRecorder{}
		extension.SetProtocol(dubboconstant.DubboProtocol, func() protocolbase.Protocol { return recorder })

		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		_, err := invokeGenericServiceRPC(ctx, genericInvocation{
			URL:           "dubbo://127.0.0.1:20880",
			Protocol:      dubboconstant.DubboProtocol,
			Serialization: dubboconstant.Hessian2Serialization,
			ServiceName:   "example.Calculator",
			MethodName:    "delay",
			Timeout:       5 * time.Second,
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline exceeded, got %v", err)
		}
		if recorder.recordedURL() != nil {
			t.Fatalf("expected Refer not to be called for expired context, got %v", recorder.recordedURL())
		}
	})

	t.Run("dubbo/slow-refer-aborts-at-deadline", func(t *testing.T) {
		releaseCh := make(chan struct{})
		doneCh := make(chan struct{})
		destroyCh := make(chan struct{})
		var releaseOnce sync.Once
		release := func() {
			releaseOnce.Do(func() { close(releaseCh) })
		}
		recorder := &genericInvokeReferenceRecorder{
			destroyCh: destroyCh,
			referHook: func(*dubbocommon.URL) {
				defer close(doneCh)
				<-releaseCh
			},
		}
		t.Cleanup(func() {
			release()
			<-doneCh
		})
		extension.SetProtocol(dubboconstant.DubboProtocol, func() protocolbase.Protocol { return recorder })

		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		startedAt := time.Now()
		_, err := invokeGenericServiceRPC(ctx, genericInvocation{
			URL:           "dubbo://127.0.0.1:20880",
			Protocol:      dubboconstant.DubboProtocol,
			Serialization: dubboconstant.Hessian2Serialization,
			ServiceName:   "example.Calculator",
			MethodName:    "delay",
			Timeout:       5 * time.Second,
		})
		elapsed := time.Since(startedAt)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline exceeded during slow Refer, got %v", err)
		}
		if elapsed > time.Second {
			t.Fatalf("expected slow Refer to abort near 80ms deadline, took %v", elapsed)
		}
		if recorder.invoked.Load() != 0 {
			t.Fatalf("expected Invoke not to run after Refer deadline, got %d calls", recorder.invoked.Load())
		}

		// Unblock the background Refer and confirm the abandoned invoker is destroyed.
		release()
		select {
		case <-destroyCh:
		case <-time.After(2 * time.Second):
			t.Fatal("expected abandoned generic service invoker to be destroyed after timeout")
		}
		if got := recorder.destroyed.Load(); got != 1 {
			t.Fatalf("expected abandoned invoker Destroy count 1, got %d", got)
		}
	})

	t.Run("dubbo/recomputes-remaining-budget-after-refer", func(t *testing.T) {
		recorder := &genericInvokeReferenceRecorder{
			referHook: func(*dubbocommon.URL) {
				time.Sleep(160 * time.Millisecond)
			},
		}
		extension.SetProtocol(dubboconstant.DubboProtocol, func() protocolbase.Protocol { return recorder })

		ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
		defer cancel()
		_, err := invokeGenericServiceRPC(ctx, genericInvocation{
			URL:           "dubbo://127.0.0.1:20880",
			Protocol:      dubboconstant.DubboProtocol,
			Serialization: dubboconstant.Hessian2Serialization,
			ServiceName:   "example.Calculator",
			MethodName:    "delay",
			Timeout:       5 * time.Second,
		})
		if err != nil {
			t.Fatalf("invoke generic service: %v", err)
		}
		if recorder.invoked.Load() != 1 {
			t.Fatalf("expected 1 Invoke call, got %d", recorder.invoked.Load())
		}
		attachments := recorder.recordedAttachments()
		rawTimeout, ok := attachments[dubboconstant.TimeoutKey].(string)
		if !ok {
			t.Fatalf("expected string timeout attachment, got %#v", attachments[dubboconstant.TimeoutKey])
		}
		parsed, err := time.ParseDuration(rawTimeout)
		if err != nil || parsed <= 0 || parsed > 230*time.Millisecond {
			t.Fatalf("expected remaining timeout <= 230ms after 160ms Refer, got %q (%v)", rawTimeout, err)
		}
	})

	t.Run("dubbo/rejects-canceled-after-refer", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		destroyCh := make(chan struct{})
		recorder := &genericInvokeReferenceRecorder{
			destroyCh: destroyCh,
			referHook: func(*dubbocommon.URL) {
				cancel()
			},
		}
		extension.SetProtocol(dubboconstant.DubboProtocol, func() protocolbase.Protocol { return recorder })

		_, err := invokeGenericServiceRPC(ctx, genericInvocation{
			URL:           "dubbo://127.0.0.1:20880",
			Protocol:      dubboconstant.DubboProtocol,
			Serialization: dubboconstant.Hessian2Serialization,
			ServiceName:   "example.Calculator",
			MethodName:    "delay",
			Timeout:       5 * time.Second,
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context canceled after Refer, got %v", err)
		}
		if recorder.invoked.Load() != 0 {
			t.Fatalf("expected Invoke not to run after cancellation, got %d calls", recorder.invoked.Load())
		}
		select {
		case <-destroyCh:
		case <-time.After(2 * time.Second):
			t.Fatal("expected canceled generic service invoker to be destroyed")
		}
		if got := recorder.destroyed.Load(); got != 1 {
			t.Fatalf("expected canceled invoker Destroy count 1, got %d", got)
		}
	})

	t.Run("dubbo/overrides-user-timeout-attachment", func(t *testing.T) {
		recorder := &genericInvokeReferenceRecorder{}
		extension.SetProtocol(dubboconstant.DubboProtocol, func() protocolbase.Protocol { return recorder })

		originalAttachments := map[string]any{
			"timeout": "5s",
			"Timeout": "6s",
			"traceId": "keep-me",
		}
		ctx := context.WithValue(context.Background(), dubboconstant.AttachmentKey, originalAttachments)
		_, err := invokeGenericServiceRPC(ctx, genericInvocation{
			URL:           "dubbo://127.0.0.1:20880",
			Protocol:      dubboconstant.DubboProtocol,
			Serialization: dubboconstant.Hessian2Serialization,
			ServiceName:   "example.Calculator",
			MethodName:    "delay",
			Timeout:       120 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("invoke generic service: %v", err)
		}
		attachments := recorder.recordedAttachments()
		rawTimeout, ok := attachments[dubboconstant.TimeoutKey].(string)
		if !ok {
			t.Fatalf("expected string timeout attachment, got %#v", attachments[dubboconstant.TimeoutKey])
		}
		parsed, err := time.ParseDuration(rawTimeout)
		if err != nil || parsed <= 0 || parsed > 120*time.Millisecond {
			t.Fatalf("expected overridden timeout in (0, 120ms], got %q (%v)", rawTimeout, err)
		}
		if _, exists := attachments["Timeout"]; exists {
			t.Fatalf("expected case-variant Timeout attachment to be stripped, got %#v", attachments)
		}
		if got := attachments["traceId"]; got != "keep-me" {
			t.Fatalf("expected non-timeout attachment traceId=keep-me, got %#v", got)
		}
		if got := originalAttachments["timeout"]; got != "5s" {
			t.Fatalf("expected caller attachments map not to be mutated, got %#v", got)
		}
	})

	t.Run("triple/150ms", func(t *testing.T) {
		recorder := &genericInvokeReferenceRecorder{}
		extension.SetProtocol(dubboconstant.TriProtocol, func() protocolbase.Protocol { return recorder })

		_, err := invokeGenericServiceRPC(context.Background(), genericInvocation{
			URL:           "tri://127.0.0.1:50051",
			Protocol:      dubboconstant.TriProtocol,
			Serialization: dubboconstant.Hessian2Serialization,
			ServiceName:   "example.Calculator",
			MethodName:    "delay",
			Timeout:       150 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("invoke generic service: %v", err)
		}
		url := recorder.recordedURL()
		if url == nil {
			t.Fatal("expected a Triple reference URL")
		}
		if got := url.GetParam(dubboconstant.TimeoutKey, ""); got != (150 * time.Millisecond).String() {
			t.Fatalf("expected reference timeout 150ms, got %q", got)
		}
		if got := url.GetParam(dubboconstant.ClusterKey, ""); got != dubboconstant.ClusterKeyFailfast {
			t.Fatalf("expected failfast cluster, got %q", got)
		}
	})
}

func TestInvokeServiceGenericInvalidArgsNoRPC(t *testing.T) {
	stores := make(map[coremodel.ResourceKind]store.ResourceStore)

	for _, kind := range []coremodel.ResourceKind{
		meshresource.InstanceKind,
		meshresource.ServiceProviderMetadataKind,
		meshresource.RPCInstanceKind,
	} {
		s := memoryst.NewMemoryResourceStore(kind)

		if err := s.Init(nil); err != nil {
			t.Fatal(err)
		}

		stores[kind] = s
	}
	ctx := &testContext{
		rm: manager.NewResourceManager(
			&testRouter{stores: stores},
			nil,
		),
	}
	instance := meshresource.NewInstanceResourceWithAttributes(
		"provider-1",
		"test-mesh",
	)

	instance.Spec.AppName = "calculator"
	instance.Spec.Ip = "127.0.0.1"
	instance.Spec.RpcPort = 20880

	if err := stores[meshresource.InstanceKind].Add(instance); err != nil {
		t.Fatal(err)
	}

	metadata := meshresource.NewServiceProviderMetadataResourceWithAttributes(
		"calculator-metadata",
		"test-mesh",
	)

	metadata.Spec.ServiceName = "example.Calculator"
	metadata.Spec.Methods = []*meshproto.Method{
		{
			Name:           "add",
			ParameterTypes: []string{"int", "int"},
			ReturnType:     "int",
		},
	}

	if err := stores[meshresource.ServiceProviderMetadataKind].Add(metadata); err != nil {
		t.Fatal(err)
	}

	rpcName := meshresource.BuildInstanceResName(
		"calculator",
		"127.0.0.1",
		20880,
	)

	rpcInstance := meshresource.NewRPCInstanceResourceWithAttributes(
		rpcName,
		"test-mesh",
	)

	rpcInstance.Spec.Name = rpcName
	rpcInstance.Spec.AppName = "calculator"
	rpcInstance.Spec.Ip = "127.0.0.1"
	rpcInstance.Spec.Port = 20880
	rpcInstance.Spec.Endpoints = []*meshproto.Endpoint{
		{
			Protocol: "dubbo",
			Port:     20880,
		},
	}

	if err := stores[meshresource.RPCInstanceKind].Add(rpcInstance); err != nil {
		t.Fatal(err)
	}

	originalRPC := invokeGenericServiceRPC

	rpcCallCount := 0

	var hasDeadline bool
	var remaining time.Duration
	var receivedTraceID any
	var receivedAttachments map[string]any
	var capturedInvocation genericInvocation

	invokeGenericServiceRPC = func(
		callCtx context.Context,
		invocation genericInvocation,
	) (any, error) {
		rpcCallCount++
		capturedInvocation = invocation
		deadline, ok := callCtx.Deadline()
		hasDeadline = ok

		if ok {
			remaining = time.Until(deadline)
		}
		attachments, ok := callCtx.Value(
			dubboconstant.AttachmentKey,
		).(map[string]any)

		if ok {
			receivedTraceID = attachments["traceId"]
			receivedAttachments = attachments
		}
		return int32(30), nil
	}
	t.Cleanup(func() {
		invokeGenericServiceRPC = originalRPC
	})

	req := model.ServiceGenericInvokeReq{
		BaseServiceReq: model.BaseServiceReq{
			Mesh:        "test-mesh",
			ServiceName: "example.Calculator",
		},
		InstanceName: "provider-1",
		MethodName:   "add",
		Signature:    "int,int->int",
		Args: []json.RawMessage{
			json.RawMessage(`"hello"`),
			json.RawMessage(`20`),
		},
		TimeoutMs: 3000,
	}

	_, err := InvokeServiceGeneric(ctx, req)

	if err == nil {
		t.Fatal("expected invalid argument type error")
	}

	var fieldErr *GenericInvokeArgumentError

	if !errors.As(err, &fieldErr) {
		t.Fatalf(
			"expected structured argument error, got %T: %v",
			err,
			err,
		)
	}

	if fieldErr.Kind != ArgumentErrorType {
		t.Fatalf(
			"expected type error, got %s",
			fieldErr.Kind,
		)
	}

	if fieldErr.Field != "args[0]" {
		t.Fatalf(
			"expected field args[0], got %s",
			fieldErr.Field,
		)
	}

	direct := req
	direct.Generic = "false"
	direct.Args = []json.RawMessage{json.RawMessage("10"), json.RawMessage("20")}
	resp, err := InvokeServiceGeneric(ctx, direct)
	var validationErr *model.ServiceGenericInvokeValidationError
	if resp != nil || !errors.As(err, &validationErr) || validationErr.Field != "generic" {
		t.Fatalf("expected a generic mode error before RPC, got %v, %v", resp, err)
	}
	if validationErr.Expected != "true, gson, bean or protobuf-json" || validationErr.Actual != "false" {
		t.Fatalf("unexpected generic mode alternatives: %+v", validationErr)
	}

	if rpcCallCount != 0 {
		t.Fatalf(
			"invalid args triggered %d RPC calls",
			rpcCallCount,
		)
	}

	req.Args = []json.RawMessage{
		json.RawMessage(`10`),
		json.RawMessage(`20`),
	}

	req.TimeoutMs = 0
	req.Attachments = map[string]string{
		"traceId": "abc",
		"timeout": "5s",
		"Timeout": "6s",
	}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
	if req.TimeoutMs != model.DefaultServiceGenericInvokeTimeoutMs {
		t.Fatalf(
			"expected default timeout %d, got %d",
			model.DefaultServiceGenericInvokeTimeoutMs,
			req.TimeoutMs,
		)
	}

	_, err = InvokeServiceGeneric(ctx, req)

	if err != nil {
		t.Fatalf("valid request failed: %v", err)
	}
	if rpcCallCount != 1 {
		t.Fatalf(
			"expected 1 RPC call, got %d",
			rpcCallCount,
		)
	}
	if !hasDeadline {
		t.Fatal("expected RPC context deadline")
	}

	expectedTimeout := time.Duration(
		model.DefaultServiceGenericInvokeTimeoutMs,
	) * time.Millisecond
	if remaining <= 0 || remaining > expectedTimeout {
		t.Fatalf(
			"unexpected remaining timeout: %v",
			remaining,
		)
	}
	if capturedInvocation.Timeout != expectedTimeout {
		t.Fatalf("expected invocation timeout %v, got %v", expectedTimeout, capturedInvocation.Timeout)
	}
	if receivedTraceID != "abc" {
		t.Fatalf(
			"expected traceId abc, got %v",
			receivedTraceID,
		)
	}
	if _, exists := receivedAttachments[dubboconstant.TimeoutKey]; exists {
		t.Fatalf("expected timeout attachment to be stripped, got %#v", receivedAttachments)
	}
	if _, exists := receivedAttachments["Timeout"]; exists {
		t.Fatalf("expected Timeout attachment to be stripped, got %#v", receivedAttachments)
	}
	if capturedInvocation.MethodName != "add" {
		t.Fatalf(
			"expected method add, got %s",
			capturedInvocation.MethodName,
		)
	}

	expectedTypes := []string{"int", "int"}

	if !reflect.DeepEqual(
		capturedInvocation.ParameterTypes,
		expectedTypes,
	) {
		t.Fatalf(
			"expected parameter types %v, got %v",
			expectedTypes,
			capturedInvocation.ParameterTypes,
		)
	}
	if len(capturedInvocation.Args) != 2 {
		t.Fatalf(
			"expected 2 decoded args, got %d",
			len(capturedInvocation.Args),
		)
	}
	if !reflect.DeepEqual(
		capturedInvocation.Args[0],
		int32(10),
	) {
		t.Fatalf(
			"expected first arg int32(10), got %T: %v",
			capturedInvocation.Args[0],
			capturedInvocation.Args[0],
		)
	}
	if !reflect.DeepEqual(
		capturedInvocation.Args[1],
		int32(20),
	) {
		t.Fatalf(
			"expected second arg int32(20), got %T: %v",
			capturedInvocation.Args[1],
			capturedInvocation.Args[1],
		)
	}
	rpcCallCount = 0
	req.Args = []json.RawMessage{
		json.RawMessage(`10`),
	}

	_, err = InvokeServiceGeneric(ctx, req)

	if err == nil {
		t.Fatal("expected argument count mismatch error")
	}

	var countErr *GenericInvokeArgumentError

	if !errors.As(err, &countErr) {
		t.Fatalf(
			"expected structured count error, got %T: %v",
			err,
			err,
		)
	}
	if countErr.Kind != ArgumentErrorCount {
		t.Errorf(
			"expected count error, got %s",
			countErr.Kind,
		)
	}
	if countErr.Field != "args" {
		t.Errorf(
			"expected field args, got %s",
			countErr.Field,
		)
	}

	if countErr.Expected != "2" {
		t.Errorf(
			"expected 2 arguments, got %s",
			countErr.Expected,
		)
	}

	if countErr.Actual != "1" {
		t.Errorf(
			"expected 1 argument, got %s",
			countErr.Actual,
		)
	}

	if rpcCallCount != 0 {
		t.Fatalf(
			"count mismatch triggered %d RPC calls",
			rpcCallCount,
		)
	}

	rpcCallCount = 0

	req.Args = []json.RawMessage{
		json.RawMessage(`10`),
		json.RawMessage(`20`),
	}

	req.Signature = "int->int"

	_, err = InvokeServiceGeneric(ctx, req)

	if err == nil {
		t.Fatal("expected unknown signature error")
	}
	if rpcCallCount != 0 {
		t.Fatalf(
			"unknown signature triggered %d RPC calls",
			rpcCallCount,
		)
	}
	var bizErr bizerror.Error

	if !errors.As(err, &bizErr) {
		t.Fatalf(
			"expected bizerror, got %T: %v",
			err,
			err,
		)
	}
	if bizErr.Code() != bizerror.NotFoundError {
		t.Fatalf(
			"expected NotFoundError, got %s",
			bizErr.Code(),
		)
	}

	var signatureErr *GenericInvokeArgumentError

	if !errors.As(err, &signatureErr) {
		t.Fatalf(
			"expected structured signature error, got %T: %v",
			err,
			err,
		)
	}
	if signatureErr.Field != "signature" {
		t.Errorf(
			"expected field signature, got %s",
			signatureErr.Field,
		)
	}
	if signatureErr.Actual != "int->int" {
		t.Errorf(
			"expected actual int->int, got %s",
			signatureErr.Actual,
		)
	}
	if signatureErr.Expected != "int,int->int" {
		t.Errorf(
			"expected int,int->int, got %s",
			signatureErr.Expected,
		)
	}
}
