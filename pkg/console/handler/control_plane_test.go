/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestPreviewIstioConfiguration(t *testing.T) {
	for _, tc := range []struct{ name, body, code string }{
		{"native service", `{"binding":{"name":"orders","namespace":"apps","servicePort":20880,"dataPlane":"native-xds","source":{"type":"kubernetes","clusterId":"cluster-b","network":"network-b","kubernetes":{"serviceName":"orders"}},"serverIdentities":["spiffe://cluster.local/ns/apps/sa/orders"],"policy":{"timeoutMillis":1500}}}`, "Success"},
		{"malformed JSON", `{`, "InvalidArgument"},
		{"missing binding", `{}`, "InvalidArgument"},
		{"invalid binding", `{"binding":{"name":"orders"}}`, "InvalidArgument"},
		{"unsupported policy", `{"binding":{"policy":{"retries":3}}}`, "InvalidArgument"},
		{"trailing JSON", `{"binding":{"name":"orders"}} {}`, "InvalidArgument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.POST("/api/v1/control-plane/istio/preview", PreviewIstioConfiguration())
			req := httptest.NewRequest(http.MethodPost, "/api/v1/control-plane/istio/preview", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			resp := decodeCommonResp(t, w)
			if w.Code != http.StatusOK || resp.Code != tc.code {
				t.Fatalf("got HTTP %d code %s, want %s: %s", w.Code, resp.Code, tc.code, w.Body.String())
			}
			if tc.code == "Success" && (!strings.Contains(w.Body.String(), "DestinationRule") || !strings.Contains(w.Body.String(), "VirtualService") || strings.Contains(w.Body.String(), "mergePatch")) {
				t.Fatal("missing typed configuration preview")
			}
		})
	}
}
