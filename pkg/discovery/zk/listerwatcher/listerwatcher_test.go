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

package listerwatcher

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/dubbogo/go-zookeeper/zk"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	mesh "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/core/resource/model"
)

// The first Children call lists the root. The second starts the recursive watch.
type disconnectingConn struct {
	children atomic.Int32
	closed   atomic.Int32
}

func (c *disconnectingConn) Get(string) ([]byte, *zk.Stat, error) {
	return nil, &zk.Stat{}, nil
}

func (c *disconnectingConn) Children(string) ([]string, *zk.Stat, error) {
	if c.closed.Load() != 0 || c.children.Add(1) == 2 {
		return nil, nil, zk.ErrConnectionClosed
	}
	return nil, &zk.Stat{}, nil
}

func (c *disconnectingConn) GetW(string) ([]byte, *zk.Stat, *zk.Watcher, error) {
	return []byte("orders"), &zk.Stat{}, &zk.Watcher{EvtCh: make(chan zk.Event)}, nil
}

func (c *disconnectingConn) ChildrenW(string) ([]string, *zk.Stat, *zk.Watcher, error) {
	return nil, &zk.Stat{}, &zk.Watcher{EvtCh: make(chan zk.Event)}, nil
}

func (c *disconnectingConn) Close() { c.closed.Add(1) }

type childDisconnectConn struct {
	disconnectingConn
	changes chan zk.Event
	reads   atomic.Int32
}

func (c *childDisconnectConn) Children(path string) ([]string, *zk.Stat, error) {
	if path == "/services" {
		return []string{"orders"}, &zk.Stat{NumChildren: 1}, nil
	}
	return c.disconnectingConn.Children(path)
}

func (c *childDisconnectConn) GetW(path string) ([]byte, *zk.Stat, *zk.Watcher, error) {
	if path != "/services/orders" {
		return nil, &zk.Stat{NumChildren: 1}, &zk.Watcher{EvtCh: make(chan zk.Event)}, nil
	}
	data := "orders"
	if c.reads.Add(1) > 1 {
		data = "updated"
	}
	return []byte(data), &zk.Stat{}, &zk.Watcher{EvtCh: c.changes}, nil
}

func TestZKWatchRetriesAfterDisconnect(t *testing.T) {
	t.Run("root", func(t *testing.T) {
		conn := &disconnectingConn{}
		checkWatchRecovery(t, conn, &conn.closed, nil)
	})
	t.Run("child", func(t *testing.T) {
		conn := &childDisconnectConn{changes: make(chan zk.Event, 1)}
		checkWatchRecovery(t, conn, &conn.closed, conn.changes)
	})
}

func checkWatchRecovery(t *testing.T, conn connection, closed *atomic.Int32, changes chan zk.Event) {
	lw := &ListerWatcher[model.Resource]{
		conn: conn, basePath: "/services", cfg: &discoverycfg.Config{ID: "mesh"},
		rk: mesh.RPCInstanceKind, newResListFunc: mesh.NewRPCInstanceResourceList,
		stopChan: make(chan struct{}), resultChan: make(chan watch.Event, 1),
		toUpsertResourceFunc: func(id, path, data string) model.Resource {
			if data == "" {
				return nil
			}
			return mesh.NewRPCInstanceResourceWithAttributes(data, id)
		},
	}
	t.Cleanup(lw.Stop)
	opts := metav1.ListOptions{}
	_, err := lw.List(opts)
	require.NoError(t, err)
	_, err = lw.Watch(opts)
	require.ErrorIs(t, err, zk.ErrConnectionClosed)
	require.Zero(t, closed.Load())
	_, err = lw.List(opts)
	require.NoError(t, err)
	w, err := lw.Watch(opts)
	require.NoError(t, err)
	select {
	case event := <-w.ResultChan():
		require.Equal(t, watch.Added, event.Type)
		require.Equal(t, "mesh/orders", event.Object.(model.Resource).ResourceKey())
	case <-time.After(3 * time.Second):
		t.Fatal("missing event from recovered watch")
	}
	if changes != nil {
		changes <- zk.Event{Type: zk.EventNodeDataChanged, Path: "/services/orders"}
		select {
		case event := <-w.ResultChan():
			require.Equal(t, "mesh/updated", event.Object.(model.Resource).ResourceKey())
		case <-time.After(3 * time.Second):
			t.Fatal("missing data update on recovered child watch")
		}
	}
	w.Stop()
	lw.Stop()
	require.EqualValues(t, 1, closed.Load())
}
