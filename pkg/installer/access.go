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

package installer

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/apache/dubbo-admin/pkg/config/app"
	auth "github.com/apache/dubbo-admin/pkg/config/console/auth"
)

// The installation record stores only the Secret name. Identity provider
// secrets must never be passed in CLI flags, deployment annotations or logs.
type consoleAccess struct {
	Providers map[string]auth.ProviderConfig `json:"providers"`
	Targets   map[string]subjects            `json:"targets"`
}
type subjects struct {
	Readers     []string `json:"readers"`
	Publishers  []string `json:"publishers"`
	Binders     []string `json:"binders"`
	Rollbackers []string `json:"rollbackers"`
	Approvers   []string `json:"approvers"`
}

func (m manager) readAccess(ctx context.Context, o Options, s *Secrets) error {
	if o.AccessSecret == "" {
		return nil
	}
	obj, err := m.get(ctx, resourceID{"v1", "Secret", o.Namespace, o.AccessSecret})
	if err != nil {
		return err
	}
	if obj == nil || obj.GetDeletionTimestamp() != nil || obj.GetLabels()[Owner] != "" {
		return fmt.Errorf("expected an external console access Secret")
	}
	value, ok, _ := unstructured.NestedString(obj.Object, "data", "access.yaml")
	data, err := base64.StdEncoding.DecodeString(value)
	var a consoleAccess
	if !ok || err != nil || len(data) > 128<<10 || yaml.UnmarshalStrict(data, &a) != nil || len(a.Providers) == 0 {
		return fmt.Errorf("invalid access.yaml in console access Secret")
	}
	cfg := auth.Config{User: "admin", Password: s.Password, ExpirationTime: 3600, SessionSecret: s.Session, Providers: a.Providers}
	if err = cfg.Validate(); err != nil {
		return fmt.Errorf("invalid identity provider configuration in console access Secret")
	}
	for id := range a.Providers {
		if strings.EqualFold(id, "local") {
			return fmt.Errorf("local is a reserved identity provider name")
		}
	}
	sites := map[string]string{o.Cluster: o.Apps}
	if o.Federation != nil {
		sites[o.Federation.Link.Remote.Cluster] = o.Federation.Link.Remote.Namespace
	}
	if len(a.Targets) != len(sites) {
		return fmt.Errorf("specify access for each cluster")
	}
	for id, ns := range sites {
		roles, ok := a.Targets[id]
		if !ok {
			return fmt.Errorf("missing access for cluster %s", id)
		}
		target := app.PlatformTarget{ID: id, Namespace: ns, Endpoint: o.endpoint(), CAFile: "/ca", TokenFile: "/token", Readers: roles.Readers, Publishers: roles.Publishers, Rollbackers: roles.Rollbackers, Binders: roles.Binders, Approvers: roles.Approvers}
		if err := target.Validate(); err != nil || !target.Allows("local:admin", false) {
			return fmt.Errorf("invalid roles for %s, include local:admin for installation verification", id)
		}
		for _, list := range [][]string{roles.Readers, roles.Publishers, roles.Rollbackers, roles.Binders, roles.Approvers} {
			for _, actor := range list {
				provider, _, _ := strings.Cut(actor, ":")
				if _, ok := a.Providers[provider]; actor != "local:admin" && !ok {
					return fmt.Errorf("unknown identity provider for %s", id)
				}
			}
		}
	}
	s.Access = &a
	s.AccessVersion = obj.GetResourceVersion()
	return nil
}
