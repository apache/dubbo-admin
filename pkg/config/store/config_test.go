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
		{"partial", "type: postgres\nmaxOpenConns: 3", ConnectionPoolConfig{MaxOpenConns: 3, MaxIdleConns: 3, ConnMaxLifetime: time.Hour, ConnMaxIdleTime: 10 * time.Minute}},
		{"custom", "type: mysql\nmaxOpenConns: 30\nmaxIdleConns: 6\nconnMaxLifetime: 30m\nconnMaxIdleTime: 5m", ConnectionPoolConfig{MaxOpenConns: 30, MaxIdleConns: 6, ConnMaxLifetime: 30 * time.Minute, ConnMaxIdleTime: 5 * time.Minute}},
		{"zero", "type: postgres\nmaxIdleConns: 0\nconnMaxLifetime: 0s\nconnMaxIdleTime: 0s", ConnectionPoolConfig{MaxOpenConns: 100}},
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
		require.NoError(t, config.FromYAML([]byte("type: mysql\n"+value), cfg))
		require.Error(t, cfg.Validate(), value)
	}
	require.Error(t, config.FromYAML([]byte("type: postgres\nconnMaxLifetime: invalid"), DefaultStoreConfig()))
}
