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

package audit

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/apache/dubbo-admin/pkg/config"
)

const DefaultMaxSnapshotBytes = 8192

type Config struct {
	config.BaseConfig
	RetentionDays    int    `json:"retentionDays" yaml:"retentionDays"`
	MaxRecords       int64  `json:"maxRecords" yaml:"maxRecords"`
	MemoryCapacity   int    `json:"memoryCapacity" yaml:"memoryCapacity"`
	CleanupInterval  string `json:"cleanupInterval" yaml:"cleanupInterval"`
	CleanupBatchSize int    `json:"cleanupBatchSize" yaml:"cleanupBatchSize"`
	QueueSize        int    `json:"queueSize" yaml:"queueSize"`
	WriteTimeout     string `json:"writeTimeout" yaml:"writeTimeout"`
	MaxSnapshotBytes int    `json:"maxSnapshotBytes" yaml:"maxSnapshotBytes"`
}

func Default() *Config {
	return &Config{
		RetentionDays: 30, MaxRecords: 100000, MemoryCapacity: 1000,
		CleanupInterval: "1h", CleanupBatchSize: 500, QueueSize: 1024,
		WriteTimeout: "2s", MaxSnapshotBytes: DefaultMaxSnapshotBytes,
	}
}

func (c *Config) UnmarshalJSON(data []byte) error {
	type plain Config
	*c = *Default()
	return json.Unmarshal(data, (*plain)(c))
}

func (c Config) Validate() error {
	if c.RetentionDays < 1 || c.RetentionDays > 3650 || c.MaxRecords < 1 || c.MaxRecords > 1_000_000_000 {
		return fmt.Errorf("invalid audit retentionDays or maxRecords")
	}
	if c.MemoryCapacity < 1 || c.MemoryCapacity > 100000 || c.QueueSize < 1 || c.QueueSize > 65536 ||
		c.CleanupBatchSize < 1 || c.CleanupBatchSize > 5000 || c.MaxSnapshotBytes < 64 || c.MaxSnapshotBytes > 60000 {
		return fmt.Errorf("invalid audit memoryCapacity, queueSize, cleanupBatchSize or maxSnapshotBytes")
	}
	if interval, err := time.ParseDuration(c.CleanupInterval); err != nil || interval < time.Second {
		return fmt.Errorf("invalid audit cleanupInterval")
	}
	if timeout, err := time.ParseDuration(c.WriteTimeout); err != nil || timeout <= 0 || timeout > time.Minute {
		return fmt.Errorf("invalid audit writeTimeout")
	}
	return nil
}
