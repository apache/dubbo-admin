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

package store

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"time"

	set "github.com/duke-git/lancet/v2/datastructure/set"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/apache/dubbo-admin/pkg/common/bizerror"
	"github.com/apache/dubbo-admin/pkg/config"
)

var _ config.Config = &Config{}

type Type = string

const (
	AddressEnvVar = "DUBBO_ADMIN_STORE_ADDRESS"

	Memory   Type = "memory"
	MySQL    Type = "mysql"
	Postgres Type = "postgres"
)

var supportTypes = set.New(Memory, MySQL, Postgres)

// Config defines the ResourceStore configuration
type Config struct {
	config.BaseConfig
	// Type of Store used in Admin
	Type            Type             `json:"type" yaml:"type"`
	Address         string           `json:"address" yaml:"address"`
	MaxOpenConns    *int             `json:"maxOpenConns,omitempty" yaml:"maxOpenConns,omitempty"`
	MaxIdleConns    *int             `json:"maxIdleConns,omitempty" yaml:"maxIdleConns,omitempty"`
	ConnMaxLifetime *metav1.Duration `json:"connMaxLifetime,omitempty" yaml:"connMaxLifetime,omitempty"`
	ConnMaxIdleTime *metav1.Duration `json:"connMaxIdleTime,omitempty" yaml:"connMaxIdleTime,omitempty"`
}

func (c *Config) Validate() error {
	if !supportTypes.Contain(c.Type) {
		return bizerror.New(bizerror.ConfigError, fmt.Sprintf("unsupported store type: %s", c.Type))
	}
	if c.Type == Memory {
		return nil
	}
	if strings.TrimSpace(c.Address) == "" {
		c.Address = os.Getenv(AddressEnvVar)
		if strings.TrimSpace(c.Address) == "" {
			return bizerror.New(bizerror.ConfigError, "store.address or "+AddressEnvVar+" is required")
		}
	}
	_, err := c.PoolConfig()
	return err
}

func (c *Config) Sanitize() {
	if c.Address != "" {
		c.Address = config.SanitizedValue
	}
}

// PoolKey distinguishes connection settings without logging the DSN.
func (c *Config) PoolKey() string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(c.Address)))
}

// ConnectionPoolConfig holds the effective database/sql limits.
type ConnectionPoolConfig struct {
	MaxIdleConns    int
	MaxOpenConns    int
	ConnMaxLifetime time.Duration
	ConnMaxIdleTime time.Duration
}

func DefaultConnectionPoolConfig() *ConnectionPoolConfig {
	return &ConnectionPoolConfig{
		MaxOpenConns:    100,
		MaxIdleConns:    10,
		ConnMaxLifetime: time.Hour,
		ConnMaxIdleTime: 10 * time.Minute,
	}
}

func (c *Config) PoolConfig() (*ConnectionPoolConfig, error) {
	pool := DefaultConnectionPoolConfig()
	if c.MaxOpenConns != nil {
		pool.MaxOpenConns = *c.MaxOpenConns
	}
	if c.MaxIdleConns != nil {
		pool.MaxIdleConns = *c.MaxIdleConns
	} else {
		pool.MaxIdleConns = min(pool.MaxIdleConns, pool.MaxOpenConns)
	}
	if c.ConnMaxLifetime != nil {
		pool.ConnMaxLifetime = c.ConnMaxLifetime.Duration
	}
	if c.ConnMaxIdleTime != nil {
		pool.ConnMaxIdleTime = c.ConnMaxIdleTime.Duration
	}
	switch {
	case pool.MaxOpenConns <= 0:
		return nil, bizerror.New(bizerror.ConfigError, "store.maxOpenConns must be positive")
	case pool.MaxIdleConns < 0 || pool.MaxIdleConns > pool.MaxOpenConns:
		return nil, bizerror.New(bizerror.ConfigError, "store.maxIdleConns must be between 0 and maxOpenConns")
	case pool.ConnMaxLifetime < 0:
		return nil, bizerror.New(bizerror.ConfigError, "store.connMaxLifetime must be non-negative")
	case pool.ConnMaxIdleTime < 0:
		return nil, bizerror.New(bizerror.ConfigError, "store.connMaxIdleTime must be non-negative")
	}
	return pool, nil
}

func DefaultStoreConfig() *Config {
	return &Config{
		Type: Memory,
	}
}
