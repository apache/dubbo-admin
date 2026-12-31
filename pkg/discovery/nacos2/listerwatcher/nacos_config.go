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
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/go-co-op/gocron"
	nacosconfigclient "github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	nacosmodel "github.com/nacos-group/nacos-sdk-go/v2/model"
	nacosvo "github.com/nacos-group/nacos-sdk-go/v2/vo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/logger"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
)

type ConfigListerWatcher[T coremodel.Resource] struct {
	rk             coremodel.ResourceKind
	cfg            *discoverycfg.Config
	configClient   nacosconfigclient.IConfigClient
	resultChan     chan watch.Event
	watchingCfg    map[string]*configWatch
	mu             sync.Mutex
	owners         map[string][]*configWatch
	failedDeletes  sync.Map // ResourceKey -> coremodel.Resource
	pendingReplay  sync.Map // ResourceKey -> replay after the source row was deleted
	scheduler      *gocron.Scheduler
	newResListFunc coremodel.NewResourceListFunc
	toResourceFunc meshresource.ToRuleResourceFunc
	blurSearch     bool
	searchExpr     string
	nacosGroup     string
	done           chan struct{}
	stopOnce       sync.Once
}

// The poller owns the subscription table. The watcher mutex serializes
// callbacks and polling updates across data IDs that share a resource key.
type configWatch struct {
	last       coremodel.Resource
	subscribed bool
	closed     bool
	lastPush   time.Time
}

func NewConfigListerWatcher(
	rk coremodel.ResourceKind,
	cfg *discoverycfg.Config,
	configClient nacosconfigclient.IConfigClient,
	toResourceFunc meshresource.ToRuleResourceFunc,
	blurSearch bool,
	searchExpr string,
	nacosGroup string,
) (*ConfigListerWatcher[coremodel.Resource], error) {
	listFunc, err := coremodel.ResourceSchemaRegistry().NewResourceListFunc(rk)
	if err != nil {
		return nil, bizerror.Wrap(err, bizerror.UnknownError,
			fmt.Sprintf("get resource schema failed, cause: %s", err.Error()))
	}
	return &ConfigListerWatcher[coremodel.Resource]{
		rk:             rk,
		cfg:            cfg,
		configClient:   configClient,
		resultChan:     make(chan watch.Event),
		watchingCfg:    make(map[string]*configWatch),
		owners:         make(map[string][]*configWatch),
		scheduler:      gocron.NewScheduler(time.UTC),
		newResListFunc: listFunc,
		toResourceFunc: toResourceFunc,
		blurSearch:     blurSearch,
		searchExpr:     searchExpr,
		nacosGroup:     nacosGroup,
		done:           make(chan struct{}),
	}, nil
}

func (lw *ConfigListerWatcher[T]) List(_ metav1.ListOptions) (k8sruntime.Object, error) {
	resList := lw.newResListFunc()
	configs, err := lw.fetchAllConfigs()
	if err != nil {
		return nil, err
	}
	resList.SetItems(configs)
	return resList, nil
}

func (lw *ConfigListerWatcher[T]) Watch(_ metav1.ListOptions) (watch.Interface, error) {
	_, err := lw.scheduler.Every(lw.cfg.Properties.ConfigWatchPeriod).Seconds().SingletonMode().Do(func() {
		startTime := time.Now()
		logger.Debugf("start fetching and processing all %s in nacos %s at %s", lw.rk, lw.nacosAddress(), startTime)
		err := lw.fetchAndProcessConfigs()
		if err != nil {
			logger.Errorf("fetchAndProcessConfigs %s in nacos %s failed, cause: %s", lw.rk, lw.nacosAddress(), err.Error())
			return
		}
		costs := time.Now().UnixMilli() - startTime.UnixMilli()
		logger.Debugf("fetchAndProcessConfigs succeed %s in nacos %s, costs %dms", lw.rk, lw.nacosAddress(), costs)

	})
	if err != nil {
		return nil, bizerror.Wrap(err, bizerror.UnknownError,
			fmt.Sprintf("fetch all metadata of nacos %s in a schedule occurs error", lw.nacosAddress()))
	}
	lw.scheduler.StartAsync()
	return lw, nil
}

// SearchConfig is paginated, and concurrent changes can shift records
// between pages. Only a complete set of distinct IDs can confirm removals.
func (lw *ConfigListerWatcher[T]) scanConfigs(pageSize int, visit func(nacosmodel.ConfigItem)) (map[string]bool, error) {
	seen := make(map[string]bool)
	total := 0
	for pageNum := 1; ; pageNum++ {
		page, err := lw.listPage(pageNum, pageSize)
		if err != nil {
			return nil, err
		}
		if pageNum == 1 {
			total = page.TotalCount
		}
		if total != page.TotalCount {
			return nil, fmt.Errorf("Nacos config count changed during scan")
		}
		for _, item := range page.PageItems {
			if seen[item.DataId] {
				return nil, fmt.Errorf("duplicate Nacos config %s during scan", item.DataId)
			}
			seen[item.DataId] = true
			visit(item)
		}
		if pageNum >= page.PagesAvailable && pageNum*pageSize >= total {
			if len(seen) != total {
				return nil, fmt.Errorf("incomplete Nacos config scan: got %d of %d", len(seen), total)
			}
			return seen, nil
		}
	}
}

func (lw *ConfigListerWatcher[T]) fetchAllConfigs() ([]coremodel.Resource, error) {
	var configs []coremodel.Resource
	initial := make(map[string]*configWatch)
	owners := make(map[string][]*configWatch)
	_, err := lw.scanConfigs(100, func(item nacosmodel.ConfigItem) {
		r := lw.toResourceFunc(lw.mesh(), item.DataId, item.Content)
		if r == nil {
			logger.Warnf("cannot convert config %s to %s in mesh %s", item.DataId, lw.rk, lw.mesh())
			return
		}
		initial[item.DataId] = &configWatch{last: r}
		key := r.ResourceKey()
		owners[key] = append(owners[key], initial[item.DataId])
		configs = append(configs, r)
	})
	if err != nil {
		return nil, err
	}
	lw.mu.Lock()
	// A delayed callback from the previous list no longer owns any key.
	for _, state := range lw.watchingCfg {
		state.closed = true
	}
	lw.watchingCfg, lw.owners = initial, owners
	lw.mu.Unlock()
	return configs, nil
}

func (lw *ConfigListerWatcher[T]) fetchAndProcessConfigs() error {
	started := time.Now()
	var failures []error
	seen, err := lw.scanConfigs(50, func(item nacosmodel.ConfigItem) {
		if err := lw.processConfig(item, started); err != nil {
			failures = append(failures, err)
		}
	})
	if err != nil {
		return errors.Join(append(failures, err)...)
	}
	for id, state := range lw.watchingCfg {
		if seen[id] {
			continue
		}
		lw.mu.Lock()
		if state.lastPush.After(started) {
			lw.mu.Unlock()
			continue
		}
		state.closed = true
		lw.replaceConfig(state, nil, started)
		lw.mu.Unlock()
		if state.subscribed {
			if err := lw.configClient.CancelListenConfig(nacosvo.ConfigParam{DataId: id, Group: lw.nacosGroup}); err != nil {
				failures = append(failures, fmt.Errorf("unsubscribe config %s: %w", id, err))
				continue
			}
		}
		delete(lw.watchingCfg, id)
	}
	// Only a complete scan can confirm that no data ID reclaimed the key.
	lw.mu.Lock()
	lw.failedDeletes.Range(func(key, value any) bool {
		lw.failedDeletes.Delete(key)
		if len(lw.owners[key.(string)]) == 0 {
			lw.send(watch.Deleted, value.(coremodel.Resource))
		}
		return true
	})
	// Once the source row is gone, DeltaFIFO suppresses a repeated delete.
	// Only replay the downstream notification, and only while unowned.
	lw.pendingReplay.Range(func(key, _ any) bool {
		if len(lw.owners[key.(string)]) == 0 {
			if replay, ok := lw.pendingReplay.LoadAndDelete(key); ok {
				replay.(func())()
			}
		}
		return true
	})
	lw.mu.Unlock()
	return errors.Join(failures...)
}

func (lw *ConfigListerWatcher[T]) RetryNotification(res coremodel.Resource, replay func()) {
	lw.pendingReplay.Store(res.ResourceKey(), replay)
}

func (lw *ConfigListerWatcher[T]) ForgetNotification(res coremodel.Resource) {
	lw.pendingReplay.Delete(res.ResourceKey())
}

// RetryDelete runs on the informer consumer. It must not acquire the
// producer mutex while a callback is blocked sending another event.
func (lw *ConfigListerWatcher[T]) RetryDelete(res coremodel.Resource) {
	lw.failedDeletes.Store(res.ResourceKey(), res)
}

func (lw *ConfigListerWatcher[T]) send(kind watch.EventType, res coremodel.Resource) {
	select {
	case lw.resultChan <- watch.Event{Type: kind, Object: res}:
	case <-lw.done:
	}
}

func (lw *ConfigListerWatcher[T]) listPage(pageNum int, pageSize int) (*nacosmodel.ConfigPage, error) {
	var searchOp string
	if lw.blurSearch {
		searchOp = "blur"
	} else {
		searchOp = "accurate"
	}
	configPage, err := lw.configClient.SearchConfig(nacosvo.SearchConfigParam{
		Search:   searchOp,
		DataId:   lw.searchExpr,
		Group:    lw.nacosGroup,
		PageNo:   pageNum,
		PageSize: pageSize,
	})
	if err != nil {
		errMsg := fmt.Sprintf("cannot do page list of config, page size %d, page num %d, nacos address %s",
			pageSize, pageNum, lw.nacosAddress())
		return nil, bizerror.Wrap(err, bizerror.NacosError, errMsg)
	}
	if configPage == nil {
		return nil, fmt.Errorf("missing Nacos config page %d", pageNum)
	}
	return configPage, nil
}

// Owners are ordered by their last publication. If the current definition
// disappears or changes keys, restore the most recent survivor. Callers hold lw.mu.
func (lw *ConfigListerWatcher[T]) replaceConfig(state *configWatch, res coremodel.Resource, started time.Time) {
	if state.last != nil {
		key := state.last.ResourceKey()
		owners := lw.owners[key]
		i := slices.Index(owners, state)
		active := i == len(owners)-1
		// A poll of unchanged content is not a new publication. Only
		// refresh the active owner, so failed store writes can still heal.
		if !started.IsZero() && res != nil && res.ResourceKey() == key &&
			coremodel.Equal(state.last.ResourceSpec(), res.ResourceSpec()) {
			state.last = res
			if active {
				lw.send(watch.Modified, res)
			}
			return
		}
		owners = slices.Delete(owners, i, i+1)
		lw.owners[key] = owners
		if active && (res == nil || res.ResourceKey() != key) {
			if len(owners) == 0 {
				delete(lw.owners, key)
				lw.send(watch.Deleted, state.last)
			} else {
				lw.send(watch.Modified, owners[len(owners)-1].last)
			}
		}
	}
	state.last = res
	if res != nil {
		key := res.ResourceKey()
		owners := lw.owners[key]
		// A push for another data ID can own this same normalized key.
		// Refresh the fallback without displacing a newer push.
		pos := len(owners)
		for !started.IsZero() && pos > 0 && owners[pos-1].lastPush.After(started) {
			pos--
		}
		lw.owners[key] = slices.Insert(owners, pos, state)
		if pos == len(owners) {
			lw.send(watch.Modified, res)
		}
	}
}

func (lw *ConfigListerWatcher[T]) processConfig(item nacosmodel.ConfigItem, started time.Time) error {
	res := lw.toResourceFunc(lw.mesh(), item.DataId, item.Content)
	state := lw.watchingCfg[item.DataId]
	if state == nil {
		state = &configWatch{}
		lw.watchingCfg[item.DataId] = state
	}
	lw.mu.Lock()
	// A push received during SearchConfig supersedes the in-flight page.
	if state.lastPush.After(started) {
		lw.mu.Unlock()
		return nil
	}
	state.closed = false
	// An invalid provider definition invalidates its previous contract.
	// Keep listening so a corrected definition can restore it.
	if res != nil || lw.rk == meshresource.ServiceProviderMetadataKind {
		lw.replaceConfig(state, res, started)
	}
	lw.mu.Unlock()
	var parseErr error
	if res == nil {
		parseErr = fmt.Errorf("cannot normalize config %s", item.DataId)
	}
	if state.subscribed {
		return parseErr
	}
	err := lw.configClient.ListenConfig(nacosvo.ConfigParam{
		DataId: item.DataId, Group: lw.nacosGroup,
		OnChange: func(_, _, id, content string) {
			lw.mu.Lock()
			defer lw.mu.Unlock()
			if state.closed {
				return
			}
			var updated coremodel.Resource
			if content != "" {
				updated = lw.toResourceFunc(lw.mesh(), id, content)
			}
			if updated == nil && lw.rk != meshresource.ServiceProviderMetadataKind {
				return
			}
			state.lastPush = time.Now()
			lw.replaceConfig(state, updated, time.Time{})
		},
	})
	if err != nil {
		return errors.Join(parseErr, fmt.Errorf("subscribe config %s: %w", item.DataId, err))
	}
	state.subscribed = true
	return parseErr
}

func (lw *ConfigListerWatcher[T]) ResourceKind() coremodel.ResourceKind {
	return lw.rk
}

func (lw *ConfigListerWatcher[T]) Stop() {
	lw.stopOnce.Do(func() {
		close(lw.done)
		lw.scheduler.Stop()
		lw.configClient.CloseClient()
	})
}

func (lw *ConfigListerWatcher[T]) ResultChan() <-chan watch.Event {
	return lw.resultChan
}

func (lw *ConfigListerWatcher[T]) TransformFunc() cache.TransformFunc {
	return nil
}

func (lw *ConfigListerWatcher[T]) nacosAddress() string {
	return lw.cfg.Address.ConfigCenter
}

func (lw *ConfigListerWatcher[T]) mesh() string {
	return lw.cfg.ID
}
