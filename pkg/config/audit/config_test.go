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
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
)

func TestAuditConfig(t *testing.T) {
	var cfg Config
	require.NoError(t, yaml.Unmarshal([]byte("retentionDays: 7\ncleanupInterval: 10m\nwriteTimeout: 500ms"), &cfg))
	require.NoError(t, cfg.Validate())
	require.Equal(t, Default().QueueSize, cfg.QueueSize)
	for _, v := range []string{"retentionDays: 0", "queueSize: -1", "maxRecords: 0", "memoryCapacity: 0", "maxSnapshotBytes: 65536", "cleanupInterval: -1h", "writeTimeout: bad", "cleanupBatchSize: 0"} {
		require.NoError(t, yaml.Unmarshal([]byte(v), &cfg))
		require.Error(t, cfg.Validate(), v)
	}
}
