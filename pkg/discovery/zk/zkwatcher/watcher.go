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

package zkwatcher

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dubbogo/go-zookeeper/zk"
)

// Connection is the subset of zk.Conn used by a recursive watch.
type Connection interface {
	GetW(string) ([]byte, *zk.Stat, *zk.Watcher, error)
	ChildrenW(string) ([]string, *zk.Stat, *zk.Watcher, error)
	ExistsW(string) (bool, *zk.Stat, *zk.Watcher, error)
	RemoveWatcher(*zk.Watcher) bool
	State() zk.State
	Close()
}

type EventType string

const (
	NodeCreated EventType = "NodeCreated"
	NodeDeleted EventType = "NodeDeleted"
	NodeChanged EventType = "NodeChanged"
)

type ZookeeperEvent struct {
	Type     EventType
	Path     string
	Data     string
	LeafNode bool
}

var errStopped = errors.New("zookeeper watcher stopped")

// RecursiveWatcher owns one snapshot and the watches installed while reading it.
// The event loop alone reconciles the tree after the initial snapshot.
type RecursiveWatcher struct {
	conn      Connection
	basePath  string
	eventChan chan ZookeeperEvent
	changes   chan watchChange
	stopChan  chan struct{}
	doneChan  chan struct{}
	mu        sync.Mutex
	started   bool
	stopped   bool
	err       error
	workers   sync.WaitGroup
	snapshot  []ZookeeperEvent
}

func NewRecursiveWatcher(conn Connection, basePath string) *RecursiveWatcher {
	rw := &RecursiveWatcher{
		conn:      conn,
		basePath:  basePath,
		eventChan: make(chan ZookeeperEvent, 1000),
		changes:   make(chan watchChange),
		stopChan:  make(chan struct{}),
		doneChan:  make(chan struct{}),
	}
	go func() {
		<-rw.stopChan
		rw.workers.Wait()
		close(rw.eventChan)
		close(rw.doneChan)
	}()
	return rw
}

// StartAsync reads the entire tree before returning, with watches already armed.
// Each RecursiveWatcher may only be started once.
func (rw *RecursiveWatcher) StartAsync() error {
	rw.mu.Lock()
	if rw.stopped {
		rw.mu.Unlock()
		return errStopped
	}
	if rw.started {
		rw.mu.Unlock()
		return errors.New("zookeeper watcher already started")
	}
	rw.started = true
	// Keep the counter positive until every initial worker has been registered.
	rw.workers.Add(1)
	rw.mu.Unlock()
	defer rw.workers.Done()

	if err := rw.watchRoot(); err != nil {
		rw.Invalidate(err)
		return err
	}
	if err := rw.checkConnection(); err != nil {
		rw.Invalidate(err)
		return err
	}
	rw.workers.Add(2)
	go rw.processChanges()
	go rw.monitorConnection()
	return rw.Err()
}

func (rw *RecursiveWatcher) Stop() {
	rw.Invalidate(nil)
	<-rw.doneChan
}

// Invalidate signals the reader to relist without waiting for watch cleanup.
func (rw *RecursiveWatcher) Invalidate(err error) {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if rw.stopped {
		return
	}
	rw.stopped = true
	rw.err = err
	close(rw.stopChan)
}

func (rw *RecursiveWatcher) Err() error {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if rw.err != nil {
		return rw.err
	}
	if rw.stopped {
		return errStopped
	}
	return nil
}

// TakeSnapshot transfers the initial tree to List. A long-lived watch only
// needs subsequent updates and should not retain the original znode data.
func (rw *RecursiveWatcher) TakeSnapshot() []ZookeeperEvent {
	snapshot := rw.snapshot
	rw.snapshot = nil
	return snapshot
}

func (rw *RecursiveWatcher) EventChan() <-chan ZookeeperEvent {
	return rw.eventChan
}

func (rw *RecursiveWatcher) Done() <-chan struct{} {
	return rw.stopChan
}

func (rw *RecursiveWatcher) watchRoot() error {
	for {
		_, err := rw.watchPathRecursively(rw.basePath, true)
		if !errors.Is(err, zk.ErrNoNode) || len(rw.snapshot) != 0 {
			return err
		}

		// An unused registry subtree may not exist yet. Keep an empty
		// snapshot while ZooKeeper watches for creation of the root.
		exists, _, watcher, err := rw.conn.ExistsW(rw.basePath)
		if err != nil {
			return fmt.Errorf("ExistsW %s: %w", rw.basePath, err)
		}
		if exists {
			// The root appeared between GetW and ExistsW. Read it now.
			rw.conn.RemoveWatcher(watcher)
			continue
		}
		rw.listen(&watchedNode{path: rw.basePath}, watcher, true)
		return nil
	}
}

// Each registration points to one node generation. Events already in flight
// for a removed subtree cannot update a later node with the same path.
type watchedNode struct {
	path      string
	stat      *zk.Stat
	children  map[string]*watchedNode
	removed   chan struct{}
	listeners sync.WaitGroup
}

type watchChange struct {
	node       *watchedNode
	childWatch bool
	event      zk.Event
}

func (rw *RecursiveWatcher) watchPathRecursively(path string, initial bool) (*watchedNode, error) {
	if err := rw.Err(); err != nil {
		return nil, err
	}
	data, stat, dataWatch, err := rw.conn.GetW(path)
	if err != nil {
		return nil, fmt.Errorf("GetW %s: %w", path, err)
	}
	node := &watchedNode{path: path, removed: make(chan struct{})}
	rw.listen(node, dataWatch, false)
	event := ZookeeperEvent{Type: NodeCreated, Path: path, Data: string(data), LeafNode: stat.NumChildren == 0}
	if initial {
		rw.snapshot = append(rw.snapshot, event)
	}
	if err := rw.Err(); err != nil {
		return nil, err
	}
	children, childStat, childWatch, err := rw.conn.ChildrenW(path)
	if err != nil {
		return nil, fmt.Errorf("ChildrenW %s: %w", path, err)
	}
	if stat.Czxid != childStat.Czxid {
		rw.conn.RemoveWatcher(childWatch)
		return nil, fmt.Errorf("zookeeper node recreated while listing %s", path)
	}
	node.stat = childStat
	rw.listen(node, childWatch, true)
	if !initial {
		rw.emit(event)
	}
	node.children = make(map[string]*watchedNode, len(children))
	for _, child := range children {
		sub, err := rw.watchPathRecursively(path+"/"+child, initial)
		if err != nil {
			return nil, err
		}
		node.children[child] = sub
	}
	return node, nil
}

func (rw *RecursiveWatcher) emit(event ZookeeperEvent) {
	select {
	case rw.eventChan <- event:
	case <-rw.stopChan:
	}
}

func (rw *RecursiveWatcher) listen(node *watchedNode, w *zk.Watcher, childWatch bool) {
	rw.workers.Add(1)
	node.listeners.Add(1)
	go func() {
		defer rw.workers.Done()
		defer node.listeners.Done()
		select {
		case <-rw.stopChan:
			rw.conn.RemoveWatcher(w)
		case <-node.removed:
			rw.conn.RemoveWatcher(w)
		case event, ok := <-w.EvtCh:
			if !ok {
				event.Err = zk.ErrConnectionClosed
			}
			select {
			case rw.changes <- watchChange{node: node, childWatch: childWatch, event: event}:
			case <-node.removed:
			case <-rw.stopChan:
			}
		}
	}()
}

func (rw *RecursiveWatcher) processChanges() {
	defer rw.workers.Done()
	for {
		select {
		case <-rw.stopChan:
			return
		case change := <-rw.changes:
			select {
			case <-change.node.removed:
				continue
			default:
			}
			if err := rw.rearm(change); err != nil {
				rw.Invalidate(err)
				return
			}
		}
	}
}

func (rw *RecursiveWatcher) rearm(change watchChange) error {
	node, event := change.node, change.event
	// The parent child watch owns removals, including all descendants.
	if event.Err == nil && event.Type == zk.EventNodeDeleted && node.path != rw.basePath {
		return nil
	}
	topologyChange := change.childWatch && event.Type == zk.EventNodeChildrenChanged
	if node.stat == nil || event.Err != nil || (!topologyChange && event.Type != zk.EventNodeDataChanged) {
		return fmt.Errorf("watch invalidated at %s: %v", node.path, event)
	}
	if !change.childWatch {
		data, stat, next, err := rw.conn.GetW(node.path)
		if err != nil {
			return fmt.Errorf("GetW %s: %w", node.path, err)
		}
		if stat.Czxid != node.stat.Czxid {
			rw.conn.RemoveWatcher(next)
			return fmt.Errorf("zookeeper node recreated while rearming %s", node.path)
		}
		rw.listen(node, next, false)
		rw.emit(ZookeeperEvent{Type: NodeChanged, Path: node.path, Data: string(data), LeafNode: stat.NumChildren == 0})
		return nil
	}
	// The client also consumes the child watch on a data change.
	children, stat, next, err := rw.conn.ChildrenW(node.path)
	if err != nil {
		return fmt.Errorf("ChildrenW %s: %w", node.path, err)
	}
	rw.listen(node, next, true)
	if node.stat.Czxid != stat.Czxid || (event.Type == zk.EventNodeDataChanged && node.stat.Cversion != stat.Cversion) {
		return fmt.Errorf("topology changed while rearming %s", node.path)
	}
	if event.Type == zk.EventNodeDataChanged {
		return nil
	}
	return rw.reconcileChildren(node, children, stat)
}

func (rw *RecursiveWatcher) reconcileChildren(node *watchedNode, children []string, stat *zk.Stat) error {
	remaining := make(map[string]*watchedNode, len(children))
	var added []string
	for _, name := range children {
		if child := node.children[name]; child != nil {
			remaining[name] = child
			delete(node.children, name)
		} else {
			added = append(added, name)
		}
	}
	// A delete/recreate can leave the same child names with different znodes.
	// If the delta cannot explain the version advance, request a fresh List.
	delta := len(node.children) + len(added)
	if delta == 0 || int(stat.Cversion-node.stat.Cversion) > delta {
		return fmt.Errorf("ambiguous child changes at %s", node.path)
	}
	for _, child := range node.children {
		rw.removeSubtree(child)
	}
	for _, name := range added {
		child, err := rw.watchPathRecursively(node.path+"/"+name, false)
		if err != nil {
			return err
		}
		remaining[name] = child
	}
	node.children, node.stat = remaining, stat
	return nil
}

func (rw *RecursiveWatcher) removeSubtree(node *watchedNode) {
	close(node.removed)
	// RemoveWatcher matches by path and type. Finish the old generation's
	// cleanup before a new registration can reuse a closed watch's path.
	node.listeners.Wait()
	for _, child := range node.children {
		rw.removeSubtree(child)
	}
	rw.emit(ZookeeperEvent{Type: NodeDeleted, Path: node.path})
}

func (rw *RecursiveWatcher) monitorConnection() {
	defer rw.workers.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := rw.checkConnection(); err != nil {
			rw.Invalidate(err)
			return
		}
		select {
		case <-rw.stopChan:
			return
		case <-ticker.C:
		}
	}
}

func (rw *RecursiveWatcher) checkConnection() error {
	state := rw.conn.State()
	if state != zk.StateHasSession && state != zk.StateConnectedReadOnly {
		return fmt.Errorf("zookeeper connection is %s", state)
	}
	return nil
}
