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
	"encoding/json"

	"github.com/apache/dubbo-admin/pkg/core/audit"
	mesh "github.com/apache/dubbo-admin/pkg/core/resource/apis/mesh/v1alpha1"
	coremodel "github.com/apache/dubbo-admin/pkg/core/resource/model"
)

// Capture only bounded metadata from the live rule while it is under the
// mutation lock. Free-form conditions, parameters and script bodies are private.
func ruleSnapshot(res coremodel.Resource, version int64) string {
	fields := map[string]any{}
	switch r := res.(type) {
	case *mesh.DynamicConfigResource:
		fields["enabled"] = r.Spec.GetEnabled()
		fields["configCount"] = len(r.Spec.GetConfigs())
	case *mesh.ConditionRouteResource:
		fields["enabled"] = r.Spec.GetEnabled()
		fields["priority"] = r.Spec.GetPriority()
		fields["conditionCount"] = len(r.Spec.GetConditions())
	case *mesh.TagRouteResource:
		fields["enabled"] = r.Spec.GetEnabled()
		fields["priority"] = r.Spec.GetPriority()
		fields["tagCount"] = len(r.Spec.GetTags())
	case *mesh.AffinityRouteResource:
		fields["enabled"] = r.Spec.GetEnabled()
		fields["ratio"] = r.Spec.GetAffinity().GetRatio()
	case *mesh.ScriptRouteResource:
		fields["enabled"] = r.Spec.GetEnabled()
		fields["sourceBytes"] = len(r.Spec.GetScript())
	default:
		return ""
	}
	if version > 0 {
		fields["versionNo"] = version
	}
	raw, _ := json.Marshal(fields)
	return string(raw)
}

func (o RuleMutationOptions) before(res coremodel.Resource) {
	if o.Audit != nil {
		o.Audit.BeforeSnapshot = ruleSnapshot(res, 0)
	}
}

func (o RuleMutationOptions) result(err error, res coremodel.Resource) {
	if o.Audit == nil {
		return
	}
	if err != nil {
		o.Audit.ErrorMessage = "rule write failed"
		return
	}
	o.Audit.Status = audit.StatusSuccess
	o.Audit.AfterSnapshot = ruleSnapshot(res, 0)
}
