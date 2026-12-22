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

package nacos2

import (
	"fmt"
	"sync/atomic"

	dubbogocom "dubbo.apache.org/dubbo-go/v3/common"
	dubbogonacos "dubbo.apache.org/dubbo-go/v3/remoting/nacos"
	nacos "github.com/nacos-group/nacos-sdk-go/v2/clients"
	nacosconfigclient "github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	nacosnamingclient "github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/common/constants"
	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
	"github.com/apache/dubbo-admin/pkg/core/clients"
	"github.com/apache/dubbo-admin/pkg/core/controller"
	"github.com/apache/dubbo-admin/pkg/core/discovery"
	"github.com/apache/dubbo-admin/pkg/core/events"
	meshresource "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/discovery/nacos2/listerwatcher"
)

func init() {
	discovery.RegisterListWatcherFactory(&Factory{
		subscribers: make([]events.Subscriber, 0),
	})
}

type Factory struct {
	subscribers []events.Subscriber
}

func (f *Factory) Support(d discoverycfg.Type) bool {
	return d == discoverycfg.Nacos2
}

// The rule watchers of one mesh share one SDK client.
type sharedConfigClient struct {
	nacosconfigclient.IConfigClient
	remaining atomic.Int32
}

func (c *sharedConfigClient) CloseClient() {
	if c.remaining.Add(-1) == 0 {
		c.IConfigClient.CloseClient()
	}
}

func (f *Factory) NewListWatchers(
	cfg *discoverycfg.Config) ([]controller.ResourceListerWatcher, error) {
	nacosConfigClient, nacosNamingClient, err := f.initNacosClients(cfg)
	if err != nil {
		return nil, err
	}
	listerWatchers, err := f.initListerWatchers(cfg, nacosConfigClient, nacosNamingClient)
	if err != nil {
		nacosConfigClient.CloseClient()
		nacosNamingClient.CloseClient()
		return nil, err
	}
	return listerWatchers, nil
}

func (f *Factory) initNacosClients(
	cfg *discoverycfg.Config,
) (nacosconfigclient.IConfigClient, nacosnamingclient.INamingClient, error) {
	if cfg.Properties.PlatformNacos != nil {
		return clients.PlatformNacosClients(cfg)
	}
	// The URL-based constructors pool clients by name. A stopped watcher
	// closes its SDK client, so each term must own a fresh pair.
	configParams, err := nacosParams(cfg.Address.ConfigCenter)
	if err != nil {
		return nil, nil, err
	}
	registryParams, err := nacosParams(cfg.Address.Registry)
	if err != nil {
		return nil, nil, err
	}
	configClient, err := nacos.NewConfigClient(configParams)
	if err != nil {
		return nil, nil, bizerror.Wrap(err, bizerror.NacosError,
			fmt.Sprintf("cannot create nacos config client for %s", cfg.ID))
	}
	namingClient, err := nacos.NewNamingClient(registryParams)
	if err != nil {
		configClient.CloseClient()
		return nil, nil, bizerror.Wrap(err, bizerror.NacosError,
			fmt.Sprintf("cannot create nacos naming client for %s", cfg.ID))
	}
	return configClient, namingClient, nil
}

func nacosParams(address string) (vo.NacosClientParam, error) {
	url, err := dubbogocom.NewURL(address)
	if err != nil {
		return vo.NacosClientParam{}, err
	}
	servers, config, err := dubbogonacos.GetNacosConfig(url)
	if err != nil {
		return vo.NacosClientParam{}, err
	}
	return vo.NacosClientParam{ServerConfigs: servers, ClientConfig: &config}, nil
}

func (f *Factory) initListerWatchers(
	cfg *discoverycfg.Config,
	configClient nacosconfigclient.IConfigClient,
	namingClient nacosnamingclient.INamingClient) ([]controller.ResourceListerWatcher, error) {
	nacosServiceLW := listerwatcher.NewNacosServiceListerWatcher(cfg, namingClient)
	nacosConfigClient := &sharedConfigClient{IConfigClient: configClient}
	dynamicConfigLW, err := listerwatcher.NewConfigListerWatcher(
		meshresource.DynamicConfigKind,
		cfg,
		nacosConfigClient,
		meshresource.ToDynamicConfigResource,
		true,
		constants.WildcardCharacter+constants.ConfiguratorRuleDotSuffix,
		constants.NacosConfigGroup,
	)
	if err != nil {
		return nil, err
	}
	conditionRouteLW, err := listerwatcher.NewConfigListerWatcher(
		meshresource.ConditionRouteKind,
		cfg,
		nacosConfigClient,
		meshresource.ToConditionRouteResource,
		true,
		constants.WildcardCharacter+constants.ConditionRuleDotSuffix,
		constants.NacosConfigGroup,
	)
	if err != nil {
		return nil, err
	}
	tagRouteLW, err := listerwatcher.NewConfigListerWatcher(
		meshresource.TagRouteKind,
		cfg,
		nacosConfigClient,
		meshresource.ToTagRouteResource,
		true,
		constants.WildcardCharacter+constants.TagRuleDotSuffix, // "*.tag-router"
		constants.NacosConfigGroup,
	)
	if err != nil {
		return nil, err
	}
	affinityRouteLW, err := listerwatcher.NewConfigListerWatcher(
		meshresource.AffinityRouteKind,
		cfg,
		nacosConfigClient,
		meshresource.ToAffinityRouteResource,
		true,
		constants.WildcardCharacter+constants.AffinityRuleDotSuffix,
		constants.NacosConfigGroup,
	)
	if err != nil {
		return nil, err
	}
	scriptRouteLW, err := listerwatcher.NewConfigListerWatcher(
		meshresource.ScriptRouteKind,
		cfg,
		nacosConfigClient,
		meshresource.ToScriptRouteResource,
		true,
		constants.WildcardCharacter+constants.ScriptRuleDotSuffix,
		constants.NacosConfigGroup,
	)
	if err != nil {
		return nil, err
	}
	serviceProviderMetadataLW, err := listerwatcher.NewConfigListerWatcher(
		meshresource.ServiceProviderMetadataKind,
		cfg,
		nacosConfigClient,
		meshresource.ToServiceProviderMetadataResource,
		true,
		constants.ServiceProviderNacosKey,
		constants.NacosConfigGroup,
	)
	if err != nil {
		return nil, err
	}
	serviceProviderMappingLW, err := listerwatcher.NewConfigListerWatcher(
		meshresource.ServiceProviderMappingKind,
		cfg,
		nacosConfigClient,
		meshresource.ToServiceProviderMappingResource,
		false,
		"",
		constants.NacosMappingGroup,
	)
	if err != nil {
		return nil, err
	}
	configWatchers := []controller.ResourceListerWatcher{
		dynamicConfigLW,
		conditionRouteLW,
		tagRouteLW,
		affinityRouteLW,
		scriptRouteLW,
		serviceProviderMetadataLW,
		serviceProviderMappingLW,
	}
	nacosConfigClient.remaining.Store(int32(len(configWatchers)))
	return append([]controller.ResourceListerWatcher{nacosServiceLW}, configWatchers...), nil
}
