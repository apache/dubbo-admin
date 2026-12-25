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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/apache/dubbo-admin/pkg/config"
)

func TestPoolConfig(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		want       ConnectionPoolConfig
	}{
		{"legacy", "type: mysql\naddress: local", ConnectionPoolConfig{MaxOpenConns: 100, MaxIdleConns: 10, ConnMaxLifetime: time.Hour, ConnMaxIdleTime: 10 * time.Minute}},
		{"partial", "type: postgres\naddress: local\nmaxOpenConns: 3", ConnectionPoolConfig{MaxOpenConns: 3, MaxIdleConns: 3, ConnMaxLifetime: time.Hour, ConnMaxIdleTime: 10 * time.Minute}},
		{"custom", "type: mysql\naddress: local\nmaxOpenConns: 30\nmaxIdleConns: 6\nconnMaxLifetime: 30m\nconnMaxIdleTime: 5m", ConnectionPoolConfig{MaxOpenConns: 30, MaxIdleConns: 6, ConnMaxLifetime: 30 * time.Minute, ConnMaxIdleTime: 5 * time.Minute}},
		{"zero", "type: postgres\naddress: local\nmaxIdleConns: 0\nconnMaxLifetime: 0s\nconnMaxIdleTime: 0s", ConnectionPoolConfig{MaxOpenConns: 100}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultStoreConfig()
			require.NoError(t, config.FromYAML([]byte(tc.yaml), cfg))
			require.NoError(t, cfg.Validate())
			got, err := cfg.PoolConfig()
			require.NoError(t, err)
			require.Equal(t, tc.want, *got)
		})
	}
}

func TestPoolConfigValidation(t *testing.T) {
	require.NoError(t, DefaultStoreConfig().Validate())
	for _, value := range []string{"maxOpenConns: 0", "maxOpenConns: -1", "maxIdleConns: -1", "maxIdleConns: 101", "connMaxLifetime: -1m", "connMaxIdleTime: -5s"} {
		cfg := DefaultStoreConfig()
		require.NoError(t, config.FromYAML([]byte("type: mysql\naddress: local\n"+value), cfg))
		field, _, _ := strings.Cut(value, ":")
		require.ErrorContains(t, cfg.Validate(), "store."+field, value)
	}
	require.Error(t, config.FromYAML([]byte("type: postgres\nconnMaxLifetime: invalid"), DefaultStoreConfig()))
}

func TestStoreAddress(t *testing.T) {
	t.Setenv(AddressEnvVar, " ")
	cfg := &Config{Type: MySQL}
	if err := cfg.Validate(); err == nil {
		t.Fatal("empty database credentials accepted")
	}
	const dsn = "private-dsn"
	t.Setenv(AddressEnvVar, dsn)
	if err := cfg.Validate(); err != nil || cfg.Address != dsn {
		t.Fatal("store address missing")
	}
	explicit := &Config{Type: Postgres, Address: "explicit"}
	if err := explicit.Validate(); err != nil || explicit.Address != "explicit" {
		t.Fatal("environment overrode explicit address")
	}
	if memory := DefaultStoreConfig(); memory.Validate() != nil || memory.Address != "" {
		t.Fatal("memory store used database credentials")
	}
	if strings.Contains(cfg.PoolKey(), dsn) || cfg.PoolKey() == explicit.PoolKey() {
		t.Fatal("unsafe connection pool identifier")
	}
	display, err := config.ConfigForDisplay(cfg)
	if err != nil || display.(*Config).Address != config.SanitizedValue || cfg.Address != dsn {
		t.Fatal("store address redaction failed")
	}
}
