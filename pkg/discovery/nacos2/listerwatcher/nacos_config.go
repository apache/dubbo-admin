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
	"sync"
	"time"

	"github.com/duke-git/lancet/v2/convertor"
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
	scheduler      *gocron.Scheduler
	newResListFunc coremodel.NewResourceListFunc
	toResourceFunc meshresource.ToRuleResourceFunc
	blurSearch     bool
	searchExpr     string
	nacosGroup     string
	done           chan struct{}
	stopOnce       sync.Once
	watchHealth    func(error)
}

// The poller owns the table and subscription state. Listener callbacks also
// update last, so serialize each data ID's updates with its final deletion.
type configWatch struct {
	mu         sync.Mutex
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
			lw.reportHealth(err)
			return
		}
		lw.reportHealth(nil)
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

func (lw *ConfigListerWatcher[T]) SetWatchHealthHandler(handler func(error)) {
	lw.watchHealth = handler
}

func (lw *ConfigListerWatcher[T]) reportHealth(err error) {
	if lw.watchHealth != nil {
		lw.watchHealth(err)
	}
}

func (lw *ConfigListerWatcher[T]) fetchAllConfigs() ([]coremodel.Resource, error) {
	configList := make([]coremodel.Resource, 0)
	pageNum := 1
	pageSize := 100
	// list all configs by page search
	for {
		configPage, err := lw.listPage(pageNum, pageSize)
		if err != nil {
			return nil, err
		}
		for _, item := range configPage.PageItems {
			r := lw.toResourceFunc(lw.mesh(), item.DataId, item.Content)
			if r == nil {
				logger.Warnf("config %s convert to %s failed in %s, raw content: %s", item.DataId, lw.rk, lw.nacosAddress(), item.Content)
				continue
			}
			// The config may disappear between the initial List and Watch.
			lw.watchingCfg[item.DataId] = &configWatch{last: r}
			configList = append(configList, r)
		}
		if configPage.TotalCount <= pageNum*pageSize {
			break
		}
		pageNum++
	}
	return configList, nil
}

func (lw *ConfigListerWatcher[T]) fetchAndProcessConfigs() error {
	pageNum := 1
	pageSize := 50
	started := time.Now()
	seen := make(map[string]bool)
	var failures []error
	// list all configs by page search
	for {
		configPage, err := lw.listPage(pageNum, pageSize)
		if err != nil {
			// A partial listing cannot prove that any config disappeared.
			return errors.Join(append(failures, err)...)
		}
		for _, item := range configPage.PageItems {
			seen[item.DataId] = true
			if err := lw.processConfig(item, started); err != nil {
				failures = append(failures, err)
			}
		}
		if configPage.TotalCount <= pageNum*pageSize {
			break
		}
		pageNum++
	}
	for id, state := range lw.watchingCfg {
		if seen[id] {
			continue
		}
		state.mu.Lock()
		if state.lastPush.After(started) {
			state.mu.Unlock()
			continue
		}
		state.closed = true
		lw.replaceConfig(state, nil)
		state.mu.Unlock()
		if state.subscribed {
			if err := lw.configClient.CancelListenConfig(nacosvo.ConfigParam{DataId: id, Group: lw.nacosGroup}); err != nil {
				failures = append(failures, fmt.Errorf("unsubscribe config %s: %w", id, err))
				continue
			}
		}
		delete(lw.watchingCfg, id)
	}
	return errors.Join(failures...)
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
	logger.Debugf("list config page, page size %d, page num %d, nacos address %s, total count %d, items %s",
		pageSize, pageNum, lw.nacosAddress(), configPage.TotalCount, convertor.ToString(configPage.PageItems))
	return configPage, nil
}

// Callers hold state.mu so a change of key cannot leave the old resource
// behind or interleave with deletion of this data ID.
func (lw *ConfigListerWatcher[T]) replaceConfig(state *configWatch, res coremodel.Resource) {
	if state.last != nil && (res == nil || state.last.ResourceKey() != res.ResourceKey()) {
		lw.send(watch.Deleted, state.last)
	}
	state.last = res
	if res != nil {
		lw.send(watch.Modified, res)
	}
}

func (lw *ConfigListerWatcher[T]) processConfig(item nacosmodel.ConfigItem, started time.Time) error {
	res := lw.toResourceFunc(lw.mesh(), item.DataId, item.Content)
	state := lw.watchingCfg[item.DataId]
	if state == nil {
		state = &configWatch{}
		lw.watchingCfg[item.DataId] = state
	}
	state.mu.Lock()
	// A push received during SearchConfig supersedes the in-flight page.
	if state.lastPush.After(started) {
		state.mu.Unlock()
		return nil
	}
	state.closed = false
	if res == nil {
		// A bad definition is positive evidence that the old contract is gone.
		// Keep listening on this ID so a corrected definition can restore it.
		if lw.rk == meshresource.ServiceProviderMetadataKind {
			lw.replaceConfig(state, nil)
		}
		state.mu.Unlock()
		return fmt.Errorf("cannot normalize config %s", item.DataId)
	}
	lw.replaceConfig(state, res)
	state.mu.Unlock()
	if state.subscribed {
		return nil
	}
	err := lw.configClient.ListenConfig(nacosvo.ConfigParam{
		DataId: item.DataId, Group: item.Group,
		OnChange: func(_, _, id, content string) {
			var updated coremodel.Resource
			if content != "" {
				updated = lw.toResourceFunc(lw.mesh(), id, content)
			}
			if updated == nil && lw.rk != meshresource.ServiceProviderMetadataKind {
				return
			}
			state.mu.Lock()
			defer state.mu.Unlock()
			if !state.closed {
				state.lastPush = time.Now()
				lw.replaceConfig(state, updated)
			}
		},
	})
	if err != nil {
		return fmt.Errorf("subscribe config %s: %w", item.DataId, err)
	}
	state.subscribed = true
	return nil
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
