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

package service

import (
	meshproto "github.com/apache/dubbo-admin/api/mesh/v1alpha1"
	"github.com/apache/dubbo-admin/pkg/console/model"
	"sigs.k8s.io/yaml"
	"testing"
)

func TestUnscopedFlowWeightSurvivesNacosYAML(t *testing.T) {
	conf := fromFlowWeightSet(model.FlowWeightSet{Weight: 87})
	b, err := yaml.Marshal(conf)
	if err != nil {
		t.Fatal(err)
	}
	var decoded meshproto.OverrideConfig
	if err = yaml.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if !isFlowWeightConfig(&decoded) || decoded.Parameters["weight"] != "87" {
		t.Fatal("lost default weight")
	}
	decoded.XGenerateByCp = false
	if isFlowWeightConfig(&decoded) {
		t.Fatal("claimed external weight")
	}
	decoded.XGenerateByCp = true
	decoded.Match.Application = &meshproto.ListStringMatch{}
	if isFlowWeightConfig(&decoded) {
		t.Fatal("claimed unrelated condition")
	}
	decoded.Match.Application = nil
	decoded.Parameters["timeout"] = "250"
	if isFlowWeightConfig(&decoded) {
		t.Fatal("claimed combined override")
	}
}
