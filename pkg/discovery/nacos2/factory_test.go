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
	"sync/atomic"
	"testing"

	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/stretchr/testify/require"

	discoverycfg "github.com/apache/dubbo-admin/pkg/config/discovery"
)

type countingConfig struct {
	config_client.IConfigClient
	closes atomic.Int32
}

func (c *countingConfig) CloseClient() { c.closes.Add(1) }

type countingNaming struct {
	naming_client.INamingClient
	closes atomic.Int32
}

func (c *countingNaming) CloseClient() { c.closes.Add(1) }

func TestSharedConfigClientClosedByLastWatcher(t *testing.T) {
	config, naming := &countingConfig{}, &countingNaming{}
	watchers, err := (&Factory{}).initListerWatchers(&discoverycfg.Config{}, config, naming)
	require.NoError(t, err)
	require.Len(t, watchers, 8)
	for i, watcher := range watchers {
		stop := watcher.(interface{ Stop() }).Stop
		done := make(chan struct{})
		go func() {
			defer close(done)
			stop()
		}()
		stop()
		<-done
		require.EqualValues(t, 1, naming.closes.Load())
		if i < len(watchers)-1 {
			require.Zero(t, config.closes.Load())
		}
	}
	require.EqualValues(t, 1, config.closes.Load())
}
