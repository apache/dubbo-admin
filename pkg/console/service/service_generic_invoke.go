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
	"fmt"
	"reflect"
	"strings"
	"time"

	hessian "github.com/apache/dubbo-go-hessian2"

	dubbo "dubbo.apache.org/dubbo-go/v3"
	"dubbo.apache.org/dubbo-go/v3/client"
	dubboconstant "dubbo.apache.org/dubbo-go/v3/common/constant"
	dubbogeneric "dubbo.apache.org/dubbo-go/v3/filter/generic"
	_ "dubbo.apache.org/dubbo-go/v3/imports"
	protocolbase "dubbo.apache.org/dubbo-go/v3/protocol/base"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	consolectx "github.com/apache/dubbo-admin/pkg/console/context"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	"github.com/apache/dubbo-admin/pkg/core/manager"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
)

const genericInvokeInstanceName = "dubbo-admin-generic-invoke"

type genericInvocation struct {
	Generic        string
	onInvoke       func()
	URL            string
	Protocol       string
	Serialization  string
	ServiceName    string
	Group          string
	Version        string
	MethodName     string
	ParameterTypes []string
	Args           []hessian.Object
	Timeout        time.Duration
}

type genericInvokeTarget struct {
	instance      *meshresource.RPCInstanceResource
	protocol      string
	port          int64
	serialization string
}

type genericServiceCreateResult struct {
	svc     *dubbogeneric.GenericService
	conn    *client.Connection
	cleanup func()
	err     error
}

var invokeGenericServiceRPC = func(callCtx context.Context, invocation genericInvocation) (any, error) {
	if callCtx == nil {
		callCtx = context.Background()
	}
	timeout, err := resolveGenericInvokeTimeout(callCtx, invocation)
	if err != nil {
		return nil, err
	}

	rpcCtx := callCtx
	var cancel context.CancelFunc
	if timeout > 0 {
		rpcCtx, cancel = context.WithTimeout(callCtx, timeout)
		defer cancel()
	}

	// TODO: Cache generic invoke clients to avoid recreating the Dubbo instance/client on every call.
	ins, err := dubbo.NewInstance(dubbo.WithName(genericInvokeInstanceName))
	if err != nil {
		return nil, err
	}

	clientOpts := []client.ClientOption{
		client.WithClientSerialization(invocation.Serialization),
	}
	switch invocation.Protocol {
	case dubboconstant.TriProtocol:
		clientOpts = append(clientOpts, client.WithClientProtocolTriple())
	case dubboconstant.DubboProtocol:
		clientOpts = append(clientOpts, client.WithClientProtocolDubbo())
	default:
		return nil, fmt.Errorf("unsupported invoke protocol %s", invocation.Protocol)
	}

	if invocation.Generic == "" {
		invocation.Generic = "true"
	}
	referenceOpts := []client.ReferenceOption{
		client.WithURL(invocation.URL),
		client.WithVersion(invocation.Version),
		client.WithGroup(invocation.Group),
		client.WithProtocol(invocation.Protocol),
		client.WithSerialization(invocation.Serialization),
		client.WithClusterFailFast(),
		client.WithGenericType(invocation.Generic),
		client.WithIDL(dubboconstant.NONIDL),
	}
	if timeout > 0 {
		clientOpts = append(clientOpts, client.WithClientRequestTimeout(timeout))
		referenceOpts = append(referenceOpts, client.WithRequestTimeout(timeout))
	}

	cli, err := ins.NewClient(clientOpts...)
	if err != nil {
		return nil, err
	}

	ref, err := newGenericServiceWithContext(rpcCtx, cli, invocation.ServiceName, invocation.Generic == "false", referenceOpts...)
	if err != nil {
		return nil, err
	}
	defer ref.cleanup()

	remainingTimeout, err := resolveGenericInvokeTimeout(rpcCtx, invocation)
	if err != nil {
		return nil, err
	}
	invokeCtx := applyGenericInvokeAttachments(rpcCtx, remainingTimeout, invocation.Generic)
	if invocation.onInvoke != nil {
		invocation.onInvoke()
	}
	if ref.conn != nil {
		args := make([]any, len(invocation.Args))
		for i, arg := range invocation.Args {
			args[i] = arg
		}
		var reply any
		err = ref.conn.CallUnary(invokeCtx, args, &reply, invocation.MethodName)
		return reply, err
	}
	return ref.svc.Invoke(invokeCtx, invocation.MethodName, invocation.ParameterTypes, invocation.Args)
}

func newGenericServiceWithContext(
	ctx context.Context,
	cli *client.Client,
	serviceName string,
	direct bool,
	opts ...client.ReferenceOption,
) (*genericServiceCreateResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	resultCh := make(chan genericServiceCreateResult)
	doneCh := make(chan struct{})
	defer close(doneCh)

	go func() {
		var capturedRefOpts *client.ReferenceOptions
		cleanup := func() {
			if capturedRefOpts == nil {
				return
			}
			if invoker := capturedRefOpts.GetInvoker(); invoker != nil {
				invoker.Destroy()
			}
		}

		var res genericServiceCreateResult
		func() {
			defer func() {
				if r := recover(); r != nil {
					cleanup()
					res = genericServiceCreateResult{
						err: fmt.Errorf("create generic service %s panicked: %v", serviceName, r),
					}
				}
			}()
			callOpts := make([]client.ReferenceOption, 0, len(opts)+1)
			callOpts = append(callOpts, opts...)
			callOpts = append(callOpts, func(refOpts *client.ReferenceOptions) {
				capturedRefOpts = refOpts
			})
			if direct {
				res.conn, res.err = cli.Dial(serviceName, callOpts...)
			} else {
				res.svc, res.err = cli.NewGenericService(serviceName, callOpts...)
			}
			if res.err != nil {
				cleanup()
				return
			}
			res.cleanup = cleanup
		}()

		select {
		case resultCh <- res:
		case <-doneCh:
			if res.cleanup != nil {
				res.cleanup()
			}
		}
	}()

	select {
	case res := <-resultCh:
		if err := ctx.Err(); err != nil {
			if res.cleanup != nil {
				res.cleanup()
			}
			return nil, err
		}
		return &res, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func applyGenericInvokeAttachments(ctx context.Context, timeout time.Duration, mode string) context.Context {
	existing := ctx.Value(dubboconstant.AttachmentKey)
	var attachments map[string]any
	switch raw := existing.(type) {
	case map[string]any:
		attachments = make(map[string]any, len(raw)+1)
		for k, v := range raw {
			if strings.EqualFold(strings.TrimSpace(k), dubboconstant.TimeoutKey) {
				continue
			}
			attachments[k] = v
		}
	case map[string]string:
		attachments = make(map[string]any, len(raw)+1)
		for k, v := range raw {
			if strings.EqualFold(strings.TrimSpace(k), dubboconstant.TimeoutKey) {
				continue
			}
			attachments[k] = v
		}
	default:
		attachments = make(map[string]any, 1)
	}

	attachments[dubboconstant.GenericKey] = mode
	if timeout > 0 {
		attachments[dubboconstant.TimeoutKey] = timeout.String()
	}
	return context.WithValue(ctx, dubboconstant.AttachmentKey, attachments)
}

func resolveGenericInvokeTimeout(callCtx context.Context, invocation genericInvocation) (time.Duration, error) {
	timeout := invocation.Timeout
	if callCtx != nil {
		if err := callCtx.Err(); err != nil {
			return 0, err
		}
		if deadline, ok := callCtx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return 0, context.DeadlineExceeded
			}
			if timeout <= 0 || remaining < timeout {
				timeout = remaining
			}
		}
	}
	if timeout <= 0 {
		return timeout, nil
	}
	return ceilTimeoutToMillisecond(timeout), nil
}

func ceilTimeoutToMillisecond(timeout time.Duration) time.Duration {
	if timeout <= time.Millisecond {
		return time.Millisecond
	}
	if rem := timeout % time.Millisecond; rem != 0 {
		return timeout - rem + time.Millisecond
	}
	return timeout
}

func InvokeServiceGeneric(ctx consolectx.Context, req model.ServiceGenericInvokeReq) (*model.ServiceGenericInvokeResp, error) {
	instanceRes, err := getGenericInvokeInstance(ctx, req.Mesh, req.InstanceName)
	if err != nil {
		return nil, err
	}

	metadataList, err := listProviderMeta(ctx, req.BaseServiceReq)
	if err != nil {
		return nil, err
	}
	selectedMetadata := make([]*meshresource.ServiceProviderMetadataResource, 0, len(metadataList))
	hessianMetadata := make([]*meshresource.ServiceProviderMetadataResource, 0, len(metadataList))
	unboundIDLMetadata := make([]*meshresource.ServiceProviderMetadataResource, 0)
	for _, metadata := range metadataList {
		if metadata == nil || metadata.Spec == nil {
			continue
		}
		bound := instanceRes.Spec.AppName != "" && metadata.Spec.ProviderAppName != "" && metadata.Spec.ProviderAppName == instanceRes.Spec.AppName
		if bound {
			selectedMetadata = append(selectedMetadata, metadata)
		}
		mode := strings.TrimSpace(metadata.Spec.Parameters[dubboconstant.IDLMode])
		switch {
		case mode == "" || strings.EqualFold(mode, dubboconstant.NONIDL):
			hessianMetadata = append(hessianMetadata, metadata)
		case !bound && strings.EqualFold(mode, dubboconstant.IDL):
			unboundIDLMetadata = append(unboundIDLMetadata, metadata)
		}
	}
	idl, err := genericInvokeIDLMode(selectedMetadata)
	if err != nil {
		return nil, err
	}
	methodMetadata := hessianMetadata
	if idl {
		methodMetadata = selectedMetadata
	}
	resolvedMethod := findMethod(methodMetadata, req.MethodName, req.Signature)
	if resolvedMethod == nil {
		if !idl && findMethod(unboundIDLMetadata, req.MethodName, req.Signature) != nil {
			return nil, bizerror.New(bizerror.InvalidArgument, "IDL provider metadata is not bound to the selected instance")
		}
		bizErr := bizerror.New(
			bizerror.NotFoundError,
			fmt.Sprintf(
				"method %s not found for service %s",
				req.MethodName,
				req.ServiceName,
			),
		)

		logger.Errorf(
			"resolve service method failed, service=%s, mesh=%s, instance=%s, method=%s, cause: %v",
			req.ServiceName,
			req.Mesh,
			req.InstanceName,
			req.MethodName,
			bizErr,
		)

		var expectedSignatures []string

		for _, method := range collectMethods(methodMetadata) {
			if method.GetName() == req.MethodName {
				expectedSignatures = append(
					expectedSignatures,
					methodSig(method),
				)
			}
		}
		if len(expectedSignatures) == 0 {
			return nil, bizErr
		}
		fieldErr := &GenericInvokeArgumentError{
			Kind:     ArgumentErrorSignature,
			Field:    "signature",
			Expected: strings.Join(expectedSignatures, " | "),
			Actual:   req.Signature,
		}
		return nil, fmt.Errorf("%w: %w", bizErr, fieldErr)
	}

	parameterTypes := resolvedMethod.GetParameterTypes()
	if len(parameterTypes) != len(req.Args) {
		fieldErr := &GenericInvokeArgumentError{
			Field:    "args",
			Expected: fmt.Sprintf("%d", len(parameterTypes)),
			Actual:   fmt.Sprintf("%d", len(req.Args)),
			Kind:     ArgumentErrorCount,
		}

		return nil, fmt.Errorf(
			"%w: %w",
			bizerror.New(
				bizerror.InvalidArgument,
				"resolved method parameter count does not match args length",
			),
			fieldErr,
		)
	}
	var decodedArgs []any
	if !idl && (req.Generic == dubboconstant.GenericSerializationGson || req.Generic == dubboconstant.GenericSerializationProtobufJson) {
		// Explicit $invoke forwards JSON documents verbatim. Avoid rounding numbers through float64.
		decodedArgs = make([]any, len(req.Args))
		for i, raw := range req.Args {
			decodedArgs[i] = string(raw)
		}
	} else if !idl {
		// CallUnary infers the wire signature from Go values, losing Java type distinctions.
		if req.Generic == "false" {
			for i, typ := range parameterTypes {
				if typ != "java.lang.String" || !strings.HasPrefix(strings.TrimSpace(string(req.Args[i])), `"`) {
					const alternatives = "true, gson, bean or protobuf-json"
					return nil, &model.ServiceGenericInvokeValidationError{
						Field: "generic", Expected: alternatives, Actual: req.Generic,
						Message: "generic=false only supports no arguments or non-null java.lang.String arguments. For other types, use " + alternatives,
					}
				}
			}
		}
		decodedArgs, err = decodeGenericInvokeArgs(parameterTypes, req.Args)
		if err != nil {
			return nil, fmt.Errorf(
				"%w: %w", bizerror.New(bizerror.InvalidArgument, "invalid generic invoke arguments"), err,
			)
		}
	}

	rpcInstanceRes, err := findRPCInstanceByInstance(ctx, instanceRes)
	if err != nil {
		return nil, err
	}
	if idl && (rpcInstanceRes.Spec.GetIp() != instanceRes.Spec.GetIp() || rpcInstanceRes.Spec.GetAppName() != instanceRes.Spec.GetAppName()) {
		return nil, bizerror.New(bizerror.InvalidArgument, "rpc instance does not match selected catalog instance")
	}

	targets, err := buildGenericInvokeTargets(rpcInstanceRes)
	if err != nil {
		return nil, err
	}

	parentCtx := context.Background()
	if ctx != nil && ctx.AppContext() != nil {
		parentCtx = ctx.AppContext()
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	callCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	if len(req.Attachments) > 0 {
		attachmentValues := make(map[string]any, len(req.Attachments))
		for key, value := range req.Attachments {
			if strings.EqualFold(strings.TrimSpace(key), dubboconstant.TimeoutKey) {
				continue
			}
			attachmentValues[key] = value
		}
		if len(attachmentValues) > 0 {
			callCtx = context.WithValue(callCtx, dubboconstant.AttachmentKey, attachmentValues)
		}
	}

	if idl {
		startedAt := time.Now()
		resp, err := invokeIDLService(callCtx, req, targets, selectedMetadata, resolvedMethod)
		if resp != nil {
			resp.ElapsedMs = time.Since(startedAt).Milliseconds()
		}
		return resp, err
	}

	hessianArgs := make([]hessian.Object, len(decodedArgs))
	for i, arg := range decodedArgs {
		hessianArgs[i] = arg
	}

	startedAt := time.Now()
	resp, err := invokeGenericServiceWithTargets(callCtx, req, targets, genericInvocation{
		Generic:        req.Generic,
		ServiceName:    req.ServiceName,
		Group:          req.Group,
		Version:        req.Version,
		MethodName:     req.MethodName,
		ParameterTypes: parameterTypes,
		Args:           hessianArgs,
		Timeout:        timeout,
	})
	resp.ElapsedMs = time.Since(startedAt).Milliseconds()
	if err != nil {
		logger.Errorf("service invoke failed, service=%s, method=%s, instance=%s, generic=%s, cause: %v",
			req.ServiceName, req.MethodName, req.InstanceName, req.Generic, err)
		return resp, bizerror.New(bizerror.InternalError, "generic invoke failed, please check server logs")
	}

	return resp, nil
}

func normalizeJSONValue(value reflect.Value) any {
	if !value.IsValid() {
		return nil
	}

	for value.Kind() == reflect.Interface || value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil
		}
		value = value.Elem()
	}

	if value.CanInterface() {
		if _, ok := value.Interface().(json.Marshaler); ok {
			return value.Interface()
		}
	}

	switch value.Kind() {
	case reflect.Map:
		normalized := make(map[string]any, value.Len())
		iter := value.MapRange()
		for iter.Next() {
			normalized[fmt.Sprint(normalizeJSONValue(iter.Key()))] = normalizeJSONValue(iter.Value())
		}
		return normalized
	case reflect.Slice, reflect.Array:
		normalized := make([]any, value.Len())
		for index := 0; index < value.Len(); index++ {
			normalized[index] = normalizeJSONValue(value.Index(index))
		}
		return normalized
	case reflect.Struct:
		return normalizeJSONStruct(value)
	default:
		if value.CanInterface() {
			return value.Interface()
		}
		return fmt.Sprint(value)
	}
}

func normalizeJSONStruct(value reflect.Value) map[string]any {
	structType := value.Type()
	normalized := make(map[string]any, structType.NumField())
	for index := 0; index < structType.NumField(); index++ {
		field := structType.Field(index)
		if field.PkgPath != "" {
			continue
		}

		fieldName := field.Name
		if jsonTag := field.Tag.Get("json"); jsonTag != "" {
			tagName := strings.TrimSpace(strings.Split(jsonTag, ",")[0])
			if tagName == "-" {
				continue
			}
			if tagName != "" {
				fieldName = tagName
			}
		}

		normalized[fieldName] = normalizeJSONValue(value.Field(index))
	}
	return normalized
}

func getGenericInvokeInstance(
	ctx consolectx.Context,
	mesh string,
	instanceName string,
) (*meshresource.InstanceResource, error) {
	instanceRes, exists, err := manager.GetByKey[*meshresource.InstanceResource](
		ctx.ResourceManager(),
		meshresource.InstanceKind,
		coremodel.BuildResourceKey(mesh, instanceName),
	)
	if err != nil {
		logger.Errorf("get instance failed, mesh=%s, instance=%s, cause: %v", mesh, instanceName, err)
		return nil, err
	}
	if !exists || instanceRes == nil || instanceRes.Spec == nil {
		return nil, bizerror.New(bizerror.NotFoundError, fmt.Sprintf("instance %s not found", instanceName))
	}
	if instanceRes.Spec.AppName == "" || instanceRes.Spec.Ip == "" || instanceRes.Spec.RpcPort <= 0 {
		return nil, bizerror.New(
			bizerror.InvalidArgument,
			fmt.Sprintf("instance %s is not a valid rpc invoke target", instanceName),
		)
	}
	return instanceRes, nil
}

func buildGenericInvokeTargets(rpcInstanceRes *meshresource.RPCInstanceResource) ([]*genericInvokeTarget, error) {
	if rpcInstanceRes == nil || rpcInstanceRes.Spec == nil {
		return nil, bizerror.New(bizerror.InvalidArgument, "rpc instance is empty")
	}
	if len(rpcInstanceRes.Spec.GetEndpoints()) == 0 {
		return nil, bizerror.New(
			bizerror.NotFoundError,
			fmt.Sprintf("rpc instance %s has no available rpc endpoints", rpcInstanceRes.Spec.GetName()),
		)
	}

	serializations := buildGenericInvokeSerializations(rpcInstanceRes)
	if len(serializations) == 0 {
		return nil, bizerror.New(
			bizerror.NotFoundError,
			fmt.Sprintf("rpc instance %s has no available serialization metadata", rpcInstanceRes.Spec.GetName()),
		)
	}
	targets := make([]*genericInvokeTarget, 0, len(rpcInstanceRes.Spec.GetEndpoints())*len(serializations))
	for _, endpoint := range rpcInstanceRes.Spec.GetEndpoints() {

		// Try every serialization on the current endpoint before moving to the next endpoint.
		for _, serialization := range serializations {
			targets = append(targets, &genericInvokeTarget{
				instance:      rpcInstanceRes,
				protocol:      endpoint.GetProtocol(),
				port:          endpoint.GetPort(),
				serialization: serialization,
			})
		}
	}
	if len(targets) == 0 {
		return nil, bizerror.New(
			bizerror.NotFoundError,
			fmt.Sprintf("rpc instance %s has no supported rpc endpoints", rpcInstanceRes.Spec.GetName()),
		)
	}
	return targets, nil
}

func buildGenericInvokeSerializations(rpcInstanceRes *meshresource.RPCInstanceResource) []string {
	candidates := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)

	appendCandidate := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		candidates = append(candidates, value)
	}

	appendCandidate(rpcInstanceRes.Spec.GetSerialization())
	for _, item := range strings.Split(rpcInstanceRes.Spec.GetPreferSerialization(), ",") {
		appendCandidate(item)
	}
	if len(candidates) == 0 {
		appendCandidate(dubboconstant.Hessian2Serialization)
	}
	return candidates
}

func invokeGenericServiceWithTargets(
	callCtx context.Context,
	req model.ServiceGenericInvokeReq,
	targets []*genericInvokeTarget,
	invocation genericInvocation,
) (*model.ServiceGenericInvokeResp, error) {
	resp := &model.ServiceGenericInvokeResp{Generic: invocation.Generic}
	var lastErr error
	for index, target := range targets {
		if callCtx.Err() != nil {
			return resp, callCtx.Err()
		}

		// Copy the base invocation so each attempt can override transport-specific fields safely.
		attemptInvocation := invocation
		attemptInvocation.Protocol = target.protocol
		attemptInvocation.Serialization = target.serialization
		attemptInvocation.URL = fmt.Sprintf("%s://%s:%d", target.protocol, target.instance.Spec.GetIp(), target.port)

		attemptInvocation.onInvoke = func() {
			resp.Protocol = target.protocol
			resp.Serialization = target.serialization
		}
		result, err := invokeGenericServiceRPC(callCtx, attemptInvocation)
		if err == nil {
			resp.RawResult = normalizeJSONValue(reflect.ValueOf(result))
			return resp, nil
		}

		lastErr = err
		logger.Warnf(
			"service invoke attempt failed, service=%s, method=%s, instance=%s, generic=%s, target=%s, protocol=%s, serialization=%s, attempt=%d/%d, cause: %v",
			req.ServiceName,
			req.MethodName,
			req.InstanceName,
			attemptInvocation.Generic,
			attemptInvocation.URL,
			target.protocol,
			target.serialization,
			index+1,
			len(targets),
			err,
		)
		if !isRetryableGenericInvokeError(err) {
			return resp, err
		}
	}

	return resp, lastErr
}

func isRetryableGenericInvokeError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, protocolbase.ErrClientClosed) ||
		errors.Is(err, protocolbase.ErrDestroyedInvoker) ||
		errors.Is(err, protocolbase.ErrNoReply) {
		return true
	}
	return false
}

func findRPCInstanceByInstance(
	ctx consolectx.Context,
	instanceRes *meshresource.InstanceResource,
) (*meshresource.RPCInstanceResource, error) {
	if instanceRes == nil || instanceRes.Spec == nil {
		return nil, bizerror.New(bizerror.InvalidArgument, "instance is empty")
	}

	rpcInstanceName := meshresource.BuildInstanceResName(
		instanceRes.Spec.AppName,
		instanceRes.Spec.Ip,
		instanceRes.Spec.RpcPort,
	)
	rpcInstanceRes, exists, err := manager.GetByKey[*meshresource.RPCInstanceResource](
		ctx.ResourceManager(),
		meshresource.RPCInstanceKind,
		coremodel.BuildResourceKey(instanceRes.Mesh, rpcInstanceName),
	)
	if err != nil {
		logger.Errorf("get rpc instance failed, mesh=%s, instance=%s, cause: %v",
			instanceRes.Mesh, instanceRes.Spec.Name, err)
		return nil, err
	}
	if exists && rpcInstanceRes != nil && rpcInstanceRes.Spec != nil {
		return rpcInstanceRes, nil
	}
	return nil, bizerror.New(
		bizerror.NotFoundError,
		fmt.Sprintf("rpc instance not found for instance %s", instanceRes.Spec.Name),
	)
}
