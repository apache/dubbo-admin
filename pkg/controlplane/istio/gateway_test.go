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

package istio

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func gatewayFixture() GatewayImport {
	return GatewayImport{Name: "echo", Consumer: "a", Provider: "b", Account: "echo", GatewayIP: "10.0.0.7",
		ServicePort: 7070, GatewayPort: 15443, Providers: []GatewayProvider{
			{"b", "10.1.0.1", 17070, 30}, {"a", "10.1.0.2", 18080, 70},
		}}
}

func TestGatewayTranslation(t *testing.T) {
	g := gatewayFixture()
	plan, err := CompileGateway(g)
	if err != nil || len(plan) != 10 {
		t.Fatalf("bad resource plan: %v, %d", err, len(plan))
	}
	g.Providers[0], g.Providers[1] = g.Providers[1], g.Providers[0]
	reversed, err := CompileGateway(g)
	if err != nil || !reflect.DeepEqual(reversed, plan) {
		t.Fatal("source ordering changed routing")
	}
	data, _ := json.Marshal(plan[7:])
	if strings.Contains(string(data), "10.1.0.") || !strings.Contains(string(data), "10.0.0.7") ||
		!strings.Contains(string(data), "spiffe://cluster.local/ns/b/sa/echo") {
		t.Fatal("invalid gateway projection")
	}
	subsets := plan[8]["spec"].(resource)["subsets"].([]resource)
	for i, prefix := range []string{"p18080-", "p17070-"} {
		subset := subsets[i]["name"].(string)
		vs := plan[3+3*i]["spec"].(resource)
		if !strings.HasPrefix(subset, prefix) || vs["hosts"].([]string)[0] != subset+".echo.b.dubbo.mesh" {
			t.Fatal("TLS passthrough and CDS subset disagree")
		}
	}
	g.Providers[0].UID = "aa"
	updated, _ := CompileGateway(g)
	if reflect.DeepEqual(updated[3], plan[3]) || !reflect.DeepEqual(updated[6], plan[6]) {
		t.Fatal("incorrect workload identity after IP reuse")
	}
}

func TestGatewayRejectInvalidInput(t *testing.T) {
	for _, change := range []func(*GatewayImport){
		func(g *GatewayImport) { g.Providers[0].UID = g.Providers[1].UID },
		func(g *GatewayImport) { g.Providers[0].IP = g.GatewayIP },
		func(g *GatewayImport) { g.GatewayIP = "127.0.0.1" },
		func(g *GatewayImport) { g.Providers[1].Port = 65536 },
		func(g *GatewayImport) { g.Providers[1].Weight = 5 },
		func(g *GatewayImport) { g.Account = "*" },
		func(g *GatewayImport) { g.Providers = nil },
	} {
		g := gatewayFixture()
		change(&g)
		if _, err := CompileGateway(g); err == nil {
			t.Errorf("accepted invalid snapshot: %+v", g)
		}
	}
}
