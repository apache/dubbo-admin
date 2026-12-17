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

package diagnostics

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/apache/dubbo-admin/pkg/config"
)

func TestEnablePprof(t *testing.T) {
	cfg := DefaultDiagnosticsConfig()
	require.False(t, cfg.EnablePprof)
	require.NoError(t, config.FromYAML([]byte("serverPort: 5681"), cfg))
	require.False(t, cfg.EnablePprof)
	require.NoError(t, config.FromYAML([]byte("enablePprof: true"), cfg))
	require.True(t, cfg.EnablePprof)
	require.Equal(t, uint32(5681), cfg.ServerPort)
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.Contains(t, string(data), `"enablePprof":true`)
}
