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
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"dubbo.apache.org/dubbo-go/v3/common"
	"dubbo.apache.org/dubbo-go/v3/common/constant"
	"dubbo.apache.org/dubbo-go/v3/common/extension"
	"dubbo.apache.org/dubbo-go/v3/protocol"
	"dubbo.apache.org/dubbo-go/v3/registry"
	"dubbo.apache.org/dubbo-go/v3/remoting"
	"dubbo.apache.org/dubbo-go/v3/remoting/getty"
	"dubbo.apache.org/dubbo-go/v3/server"

	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	discovery "github.com/apache/dubbo-admin/pkg/config/discovery"
)

type nacosEvents chan *registry.ServiceEvent

func (events nacosEvents) Notify(event *registry.ServiceEvent) { events <- event }
func (events nacosEvents) NotifyAll(batch []*registry.ServiceEvent, done func()) {
	for _, event := range batch {
		events.Notify(event)
	}
	if done != nil {
		done()
	}
}

func TestNacosFirstProviderRemoval(t *testing.T) {
	addr := os.Getenv("DUBBO_ADMIN_E2E_NACOS_ADDR")
	if addr == "" {
		t.Skip("set DUBBO_ADMIN_E2E_NACOS_ADDR to a disposable Nacos server")
	}
	service := fmt.Sprintf("demo.MCPRemoval%d", time.Now().UnixNano())
	if !strings.Contains(addr, "://") {
		addr = "nacos://" + addr
	}
	regURL, err := common.NewURL(addr,
		common.WithParamsValue(constant.RegistryNamespaceKey, service),
		common.WithParamsValue(constant.NacosCacheDirKey, t.TempDir()),
		common.WithParamsValue(constant.NacosLogDirKey, t.TempDir()))
	require.NoError(t, err)
	reg, err := extension.GetRegistry(nacosInterfaceProtocol, regURL)
	require.NoError(t, err)
	defer reg.Destroy()

	provider, err := common.NewURL("tri://127.0.0.1:50051/"+service,
		common.WithParamsValue(constant.InterfaceKey, service),
		common.WithParamsValue(constant.RegistryRoleKey, strconv.Itoa(common.PROVIDER)))
	require.NoError(t, err)
	consumer := provider.Clone()
	consumer.SetParam(constant.RegistryRoleKey, strconv.Itoa(common.CONSUMER))
	events := make(nacosEvents, 8)
	expect := func(action remoting.EventType, port string) {
		t.Helper()
		select {
		case event := <-events:
			require.Equal(t, action, event.Action)
			require.Equal(t, port, event.Service.Port)
		case <-time.After(5 * time.Second):
			t.Fatalf("missing %s for port %s", action, port)
		}
	}
	require.NoError(t, reg.Register(provider))
	require.NoError(t, reg.LoadSubscribeInstances(consumer, events))
	require.NoError(t, reg.Subscribe(consumer, events))
	expect(remoting.EventTypeAdd, "50051")
	require.NoError(t, reg.UnRegister(provider))
	expect(remoting.EventTypeDel, "50051")
	next := provider.Clone()
	next.Port = "50052"
	require.NoError(t, reg.Register(next))
	expect(remoting.EventTypeAdd, "50052")
}

func TestDubboProviderShutdownDoesNotSpinOnEOF(t *testing.T) {
	// A draining Java provider accepts and immediately closes new connections.
	// Bound the listener as well as the observation window, even on regression.
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer listener.Close()
	endpoint, err := common.NewURL("dubbo://" + listener.Addr().String() + "/demo.OrderService")
	require.NoError(t, err)
	// The SDK closes the pool when EOF removes its last session. Calling
	// Client.Close here would race that path and mask provider-initiated shutdown.
	client := getty.NewClient(getty.Options{ConnectTimeout: time.Second})
	require.NoError(t, client.Connect(endpoint))
	require.NoError(t, listener.SetDeadline(time.Now().Add(500*time.Millisecond)))
	// Allow normal connection pool startup, but never a tight redial loop.
	for i := 0; i < 5; i++ {
		conn, err := listener.AcceptTCP()
		if i > 0 && errors.Is(err, os.ErrDeadlineExceeded) {
			return
		}
		require.NoError(t, err)
		require.NoError(t, conn.Close())
	}
	t.Fatal("Dubbo transport repeatedly redialed a closing provider on EOF")
}

type AttemptProvider struct{ attempts atomic.Int32 }

func (p *AttemptProvider) Call(name string) (string, error) {
	p.attempts.Add(1)
	if name == "fail" {
		return "", errors.New("provider rejected the request")
	}
	switch name {
	case "slow":
		time.Sleep(100 * time.Millisecond)
	case "long":
		time.Sleep(3200 * time.Millisecond)
	}
	return "ok " + name, nil
}

func startAttemptProvider(t *testing.T, serviceName, wire string) (*AttemptProvider, int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	provider := &AttemptProvider{}
	var wireOption protocol.Option = protocol.WithDubbo()
	if wire == constant.TriProtocol {
		wireOption = protocol.WithTriple()
	}
	srv, err := server.NewServer(
		server.WithServerProtocol(wireOption, protocol.WithPort(port)),
		server.WithServerNotRegister(),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.RegisterService(provider, server.WithInterface(serviceName),
		server.WithSerialization(constant.Hessian2Serialization), server.WithNotRegister()); err != nil {
		t.Fatal(err)
	}
	export := srv.GetServiceOptionsByInterfaceName(serviceName)
	if export == nil {
		t.Fatal("service registration missing")
	}
	if err := export.Export(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(export.Unexport)

	return provider, port
}

// Refresh the SDK directory after a Triple request reaches the provider but
// before the generic response filter has finished using the selected invoker.
func checkInFlightUpdate(t *testing.T, provider *AttemptProvider, call func() (any, error), update func()) {
	t.Helper()
	want := provider.attempts.Load() + 1
	done := make(chan struct{})
	var value any
	var err error
	go func() {
		defer close(done)
		value, err = call()
	}()
	require.Eventually(t, func() bool { return provider.attempts.Load() == want }, time.Second, time.Millisecond)
	update()
	<-done
	require.NoError(t, err)
	require.Equal(t, "ok slow", value)
	require.Equal(t, want, provider.attempts.Load())
}

func TestRegistryBackedWireAttempts(t *testing.T) {
	for _, wire := range []string{constant.DubboProtocol, constant.TriProtocol} {
		t.Run(wire, func(t *testing.T) {
			serviceName := "org.apache.dubbo.mcp.AttemptProvider" + wire
			provider, port := startAttemptProvider(t, serviceName, wire)

			registries := make(chan *registry.MockRegistry, 1)
			t.Cleanup(func() { extension.SetRegistry(zkInterfaceProtocol, newZooKeeperInterfaceRegistry) })
			extension.SetRegistry(zkInterfaceProtocol, func(url *common.URL) (registry.Registry, error) {
				reg, err := registry.NewMockRegistry(url)
				if err == nil {
					registries <- reg.(*registry.MockRegistry)
					reg = interfaceRegistry{reg}
				}
				return reg, err
			})
			config := &discovery.Config{ID: "wire-" + wire, Type: discovery.Zookeeper, Address: discovery.AddressConfig{
				Registry: fmt.Sprintf("zookeeper://127.0.0.1:%d", port),
			}}
			op := &meshproto.MCPOperation{
				ServiceName: serviceName, MethodName: "Call", Protocol: wire,
				ParameterTypes: []string{"java.lang.String"},
			}
			consumer := NewClient()
			type response struct {
				value any
				err   error
			}
			firstCall := make(chan response, 1)
			go func() {
				value, err := consumer.Call(context.Background(), "wire-mesh", config, constant.RegistryTypeInterface, op, []any{"hello"}, 2*time.Second)
				firstCall <- response{value: value, err: err}
			}()
			var callErr *CallError
			var reg *registry.MockRegistry
			select {
			case reg = <-registries:
			case <-time.After(2 * time.Second):
				t.Fatal("registry was not created")
			}
			providerURL := common.NewURLWithOptions(
				common.WithProtocol(wire), common.WithIp("127.0.0.1"),
				common.WithPort(strconv.Itoa(port)), common.WithPath(serviceName),
				common.WithMethods([]string{"Call"}),
				common.WithParamsValue(constant.ClusterKey, safeClusterName),
				common.WithParamsValue(constant.RetriesKey, "0"),
				// Java advertises generic=false on a normal typed service.
				common.WithParamsValue(constant.GenericKey, "false"),
			)
			publish := func(providerURL *common.URL) {
				t.Helper()
				done := make(chan struct{})
				go func() {
					reg.MockEvents([]*registry.ServiceEvent{{Action: remoting.EventTypeAdd, Service: providerURL.Clone()}})
					close(done)
				}()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Fatal("registry event not consumed")
				}
			}
			select {
			case result := <-firstCall:
				t.Fatalf("cold call returned before registry notification: %v", result.err)
			case <-time.After(25 * time.Millisecond):
			}
			publish(providerURL)
			var result response
			select {
			case result = <-firstCall:
			case <-time.After(3 * time.Second):
				t.Fatal("cold call did not complete")
			}
			value, err := result.value, result.err
			if err != nil || value != "ok hello" || provider.attempts.Load() != 1 {
				t.Fatalf("cold wire call value=%v error=%v attempts=%d", value, err, provider.attempts.Load())
			}
			safe := consumer.refs[referenceKey{
				mesh: "wire-mesh", registryID: config.ID, registryURL: config.Address.Registry,
				mode: constant.RegistryTypeInterface, service: serviceName, protocol: wire,
			}].options.GetInvoker().(*safeInvoker)

			// A request queued behind a directory refresh still has its own
			// deadline. Releasing the writer must not cause a late dispatch.
			safe.ready.mu.Lock()
			_, blockedErr := consumer.Call(context.Background(), "wire-mesh", config, constant.RegistryTypeInterface, op, []any{"queued"}, 20*time.Millisecond)
			safe.ready.mu.Unlock()
			require.ErrorAs(t, blockedErr, &callErr)
			require.Equal(t, NotExecuted, callErr.Outcome)
			require.ErrorIs(t, blockedErr, context.DeadlineExceeded)
			require.EqualValues(t, 1, provider.attempts.Load())

			// A governance update may replace the reference's effective URL
			// after its cluster has already been constructed.
			referenceURL := safe.dir.GetURL().SubURL
			for _, setting := range []struct{ name, key, value string }{
				{"cluster", constant.ClusterKey, constant.ClusterKeyBroadcast},
				{"retries", constant.RetriesKey, "2"},
				{"method retries", "methods.Call.retries", "1"},
			} {
				t.Run(setting.name, func(t *testing.T) {
					previous := referenceURL.GetParam(setting.key, "")
					referenceURL.SetParam(setting.key, setting.value)
					_, err := consumer.Call(context.Background(), "wire-mesh", config, constant.RegistryTypeInterface, op, []any{"hello"}, 2*time.Second)
					if !errors.As(err, &callErr) || callErr.Outcome != NotExecuted || provider.attempts.Load() != 1 {
						t.Fatalf("unsafe call error=%v attempts=%d", err, provider.attempts.Load())
					}
					referenceURL.SetParam(setting.key, previous)
				})
			}
			value, err = consumer.Call(context.Background(), "wire-mesh", config, constant.RegistryTypeInterface, op, []any{"hello"}, 2*time.Second)
			if err != nil || value != "ok hello" || provider.attempts.Load() != 2 {
				t.Fatalf("recovered wire call value=%v error=%v attempts=%d", value, err, provider.attempts.Load())
			}
			_, err = consumer.Call(context.Background(), "wire-mesh", config, constant.RegistryTypeInterface, op, []any{"fail"}, 2*time.Second)
			if !errors.As(err, &callErr) || callErr.Outcome != RemoteError || provider.attempts.Load() != 3 {
				t.Fatalf("provider error=%v attempts=%d", err, provider.attempts.Load())
			}
			_, err = consumer.Call(context.Background(), "wire-mesh", config, constant.RegistryTypeInterface, op, []any{"slow"}, 20*time.Millisecond)
			if !errors.As(err, &callErr) || callErr.Outcome != UnknownOutcome || provider.attempts.Load() != 4 {
				t.Fatalf("timed-out call error=%v attempts=%d", err, provider.attempts.Load())
			}
			if wire == constant.TriProtocol {
				checkInFlightUpdate(t, provider, func() (any, error) {
					return consumer.Call(context.Background(), "wire-mesh", config, constant.RegistryTypeInterface, op, []any{"slow"}, 2*time.Second)
				}, func() {
					reg.MockEvent(&registry.ServiceEvent{Action: remoting.EventTypeDel, Service: providerURL.Clone()})
				})
				require.Eventually(t, func() bool { return !safe.IsAvailable() }, time.Second, time.Millisecond)
			}
			if wire == constant.DubboProtocol && !testing.Short() {
				value, err := consumer.Call(context.Background(), "wire-mesh", config, constant.RegistryTypeInterface, op, []any{"long"}, 6*time.Second)
				if err != nil || value != "ok long" || provider.attempts.Load() != 5 {
					t.Fatalf("call past SDK default timeout value=%v error=%v attempts=%d", value, err, provider.attempts.Load())
				}
			}
		})
	}
}
