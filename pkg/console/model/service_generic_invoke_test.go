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

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestServiceGenericInvokeReqDefaultTimeout(t *testing.T) {
	req := ServiceGenericInvokeReq{
		BaseServiceReq: BaseServiceReq{
			Mesh:        "test",
			ServiceName: "com.example.EchoService",
		},
		InstanceName: "provider-1",
		MethodName:   "echo",
		Signature:    "java.lang.String",
		TimeoutMs:    0,
	}

	if err := req.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}

	if req.TimeoutMs != 3000 {
		t.Fatalf(
			"expected timeout 3000, got %d",
			req.TimeoutMs,
		)
	}
}

func TestServiceGenericInvokeMode(t *testing.T) {
	for _, mode := range []string{"", "true", "false", "gson", "bean", "protobuf-json", "protobuf", " GSON "} {
		t.Run(mode, func(t *testing.T) {
			req := ServiceGenericInvokeReq{BaseServiceReq: BaseServiceReq{Mesh: "mesh", ServiceName: "Echo"}, InstanceName: "instance", MethodName: "echo", Signature: "echo(java.lang.String)", Generic: mode}
			require.NoError(t, req.Validate())
			require.Equal(t, DefaultServiceGenericInvokeTimeoutMs, req.TimeoutMs)
			if mode == "" {
				require.Equal(t, "true", req.Generic)
			}
			if mode == " GSON " {
				require.Equal(t, "gson", req.Generic)
			}
			if mode == "false" {
				require.Equal(t, "false", req.Generic)
			}
		})
	}
	req := ServiceGenericInvokeReq{Generic: "unknown"}
	var modeErr *ServiceGenericInvokeValidationError
	require.ErrorAs(t, req.Validate(), &modeErr)
	require.Equal(t, "unknown", modeErr.Actual)
	require.Equal(t, "generic", modeErr.Field)
}
