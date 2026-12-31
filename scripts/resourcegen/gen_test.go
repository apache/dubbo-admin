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

package main

import (
	"bytes"
	"go/format"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRegenerateRPCInstance(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, resourceTemplate.Execute(&buf, struct {
		Package   string
		Resources []ResourceInfo
	}{"mesh", []ResourceInfo{{Name: "RPCInstance", ProtoType: "RPCInstance"}}}))
	generated, err := format.Source(buf.Bytes())
	require.NoError(t, err)
	current, err := os.ReadFile("../../pkg/core/resource/apis/mesh/v1alpha1/rpcinstance_types.go")
	require.NoError(t, err)
	require.Equal(t, string(current), string(generated))
}
