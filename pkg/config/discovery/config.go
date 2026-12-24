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

package discovery

import (
	"fmt"
	"unicode/utf8"

	"github.com/duke-git/lancet/v2/strutil"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/config"
)

type Type string

const (
	Zookeeper Type = "zookeeper"
	Nacos2    Type = "nacos2"
	// Mock is only for develop and test
	Mock Type = "mock"
)

const (
	defaultConfigWatchPeriod  = 30
	defaultServiceWatchPeriod = 30
)

// Config defines Discovery configuration
type Config struct {
	config.BaseConfig
	ID         string        `json:"id" yaml:"id"`
	Name       string        `json:"name" yaml:"name"`
	Type       Type          `json:"type" yaml:"type"`
	Address    AddressConfig `json:"address" yaml:"address"`
	Properties Properties    `json:"properties" yaml:"properties"`
}

// AddressConfig defines Discovery Engine address
type AddressConfig struct {
	Registry       string `json:"registry" yaml:"registry"`
	ConfigCenter   string `json:"configCenter" yaml:"configCenter"`
	MetadataReport string `json:"metadataReport" yaml:"metadataReport"`
}

type Properties struct {
	// Structured registry settings for the bundled platform. Credentials stay
	// outside the discovery URL and the configuration displayed by Admin.
	ZookeeperAuth      bool           `json:"zookeeperAuth,omitempty" yaml:"zookeeperAuth,omitempty"`
	PlatformNacos      *PlatformNacos `json:"platformNacos,omitempty" yaml:"platformNacos,omitempty"`
	ConfigWatchPeriod  int            `json:"configWatchPeriod" yaml:"configWatchPeriod"`
	ServiceWatchPeriod int            `json:"serviceWatchPeriod" yaml:"serviceWatchPeriod"`
}

type PlatformNacos struct {
	Namespace string `json:"namespace" yaml:"namespace"`
	Group     string `json:"group" yaml:"group"`
	Auth      bool   `json:"auth" yaml:"auth"`
}

func (c *Config) PreProcess() error {
	// if config center or metadata report is not set, use registry address
	if strutil.IsBlank(c.Address.ConfigCenter) {
		c.Address.ConfigCenter = c.Address.Registry
	}
	if strutil.IsBlank(c.Address.MetadataReport) {
		c.Address.MetadataReport = c.Address.Registry
	}
	if c.Properties.ServiceWatchPeriod <= 0 {
		c.Properties.ServiceWatchPeriod = defaultServiceWatchPeriod
		c.Properties.ConfigWatchPeriod = defaultConfigWatchPeriod
	}
	return nil
}

func (c *Config) Validate() error {
	if scoped := c.Properties.PlatformNacos; scoped != nil && (c.Type != Nacos2 || strutil.IsBlank(scoped.Group) || (c.Address.ConfigCenter != "" && c.Address.ConfigCenter != c.Address.Registry)) {
		return bizerror.New(bizerror.InvalidArgument, "platform Nacos requires one endpoint and an explicit naming group")
	}
	if strutil.IsBlank(c.ID) {
		return bizerror.New(bizerror.InvalidArgument, "discovery id is needed")
	}
	// A ZooKeeper event key includes the mesh separator, a nanosecond
	// timestamp with its dash and the shortest supported metadata ID.
	const maxZKMeshLength = 255 - len("/") - len("1700000000000000000-") - len("zk:") - 32
	if c.Type == Zookeeper && utf8.RuneCountInString(c.ID) > maxZKMeshLength {
		return bizerror.New(bizerror.InvalidArgument, fmt.Sprintf("ZooKeeper discovery id must not exceed %d characters", maxZKMeshLength))
	}
	if strutil.IsBlank(c.Name) {
		return bizerror.New(bizerror.InvalidArgument, "discovery name is needed")
	}
	if strutil.IsBlank(string(c.Type)) {
		return bizerror.New(bizerror.InvalidArgument, "discovery type is needed")
	}
	if strutil.IsBlank(c.Address.Registry) && c.Type != Mock {
		return bizerror.New(bizerror.InvalidArgument, "discovery address is needed")
	}
	return nil
}
