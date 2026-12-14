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

package app

import (
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// PlatformTarget is an explicit namespace-scoped discovery and governance source.
// Token and CA are file paths so rotating projected credentials never enter configuration logs.
type PlatformTarget struct {
	Approvers   []string `json:"approvers,omitempty" yaml:"approvers,omitempty"`
	Zookeeper   string   `json:"zookeeper,omitempty" yaml:"zookeeper,omitempty"`
	Traditional string   `json:"traditional,omitempty" yaml:"traditional,omitempty"`
	ID          string   `json:"id" yaml:"id"`
	Namespace   string   `json:"namespace" yaml:"namespace"`
	Endpoint    string   `json:"endpoint" yaml:"endpoint"`
	CAFile      string   `json:"caFile" yaml:"caFile"`
	TokenFile   string   `json:"tokenFile" yaml:"tokenFile"`
	Readers     []string `json:"readers" yaml:"readers"`
	Binders     []string `json:"binders" yaml:"binders"`
	Rollbackers []string `json:"rollbackers" yaml:"rollbackers"`
	Publishers  []string `json:"publishers" yaml:"publishers"`
}

func (t PlatformTarget) Validate() error {
	origin, err := url.Parse(t.Endpoint)
	if err != nil || origin.Scheme != "https" || origin.User != nil || origin.Hostname() == "" || origin.Path != "" ||
		origin.RawQuery != "" || origin.Fragment != "" || !filepath.IsAbs(t.TokenFile) || !filepath.IsAbs(t.CAFile) {
		return fmt.Errorf("platform requires a controller HTTPS origin and absolute CA and token file paths")
	}
	if len(validation.IsDNS1123Label(t.ID)) != 0 || len(validation.IsDNS1123Label(t.Namespace)) != 0 || len(t.Publishers)+len(t.Readers)+len(t.Binders)+len(t.Rollbackers) == 0 {
		return fmt.Errorf("platform requires a valid ID, namespace and explicit subjects")
	}
	if len(t.Approvers) > 0 {
		for _, subject := range append(slices.Clone(t.Publishers), t.Rollbackers...) {
			if !slices.ContainsFunc(t.Approvers, func(other string) bool { return other != subject }) {
				return fmt.Errorf("no independent approver for %s", subject)
			}
		}
	}
	for _, list := range [][]string{t.Readers, t.Publishers, t.Binders, t.Rollbackers, t.Approvers} {
		for _, subject := range list {
			if subject != strings.TrimSpace(subject) || !strings.Contains(subject, ":") || strings.HasPrefix(subject, ":") || strings.HasSuffix(subject, ":") {
				return fmt.Errorf("use a qualified platform subject")
			}
		}
	}
	return nil
}

func (t PlatformTarget) Allows(subject string, publish bool) bool {
	return subject != "" && (slices.Contains(t.Publishers, subject) || !publish && (slices.Contains(t.Readers, subject) || t.CanBind(subject) || t.CanRollback(subject) || t.CanApprove(subject)))
}

func (t PlatformTarget) CanApprove(subject string) bool {
	return subject != "" && slices.Contains(t.Approvers, subject)
}

func (t PlatformTarget) CanBind(subject string) bool {
	return subject != "" && slices.Contains(t.Binders, subject)
}
func (t PlatformTarget) CanRollback(subject string) bool {
	return subject != "" && slices.Contains(t.Rollbackers, subject)
}

// Each traditional catalog inherits the same subject permissions as its platform.
func (t PlatformTarget) HasCatalog() bool { return t.Traditional != "" || t.Zookeeper != "" }
func (t PlatformTarget) OwnsCatalog(mesh string) bool {
	return mesh != "" && (mesh == t.Traditional || mesh == t.Zookeeper)
}
