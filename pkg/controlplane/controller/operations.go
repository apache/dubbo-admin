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

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	authentication "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

const (
	AdminAudience = "dubbo.apache.org/console"
	OperationPath = "/v1/admin/"
)

type Operation struct {
	Decision  Decision      `json:"decision"`
	Binding   MappingChange `json:"binding"`
	Cluster   string        `json:"cluster"`
	Namespace string        `json:"namespace"`
	Name      string        `json:"name,omitempty"`
	Actor     string        `json:"actor"`
	Change    ChangeRequest `json:"change"`
}

// Admin is trusted to establish the user identity and check permissions. Its
// audience-restricted credential is distinct from every workload credential.
func (p *Platform) Operations(adminAccount string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" || adminAccount == "" || (p.Federation != nil && !p.Federation.Console) {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		review, err := p.Kube.AuthenticationV1().TokenReviews().Create(r.Context(), &authentication.TokenReview{Spec: authentication.TokenReviewSpec{
			Token: token, Audiences: []string{AdminAudience}}}, metav1.CreateOptions{})
		if err != nil || !review.Status.Authenticated || review.Status.Error != "" || !slices.Contains(review.Status.Audiences, AdminAudience) ||
			review.Status.User.Username != adminAccount {
			http.Error(w, "unauthorized console identity", http.StatusForbidden)
			return
		}
		var op Operation
		if err := workload.Decode(http.MaxBytesReader(w, r.Body, 64<<10), &op); err != nil || strings.TrimSpace(op.Actor) == "" || op.Cluster == "" {
			http.Error(w, "invalid operation", http.StatusBadRequest)
			return
		}
		action := strings.TrimPrefix(r.URL.Path, OperationPath)
		var result any
		if op.Cluster == p.Cluster && op.Namespace == p.Namespace {
			result, err = p.Operate(r.Context(), action, op)
		} else if p.Federation != nil && p.Federation.Forward != nil {
			result, err = p.Federation.Forward(r.Context(), action, op)
		} else {
			http.Error(w, "invalid operation scope", http.StatusForbidden)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
}

func (p *Platform) Operate(ctx context.Context, action string, req Operation) (any, error) {
	switch action {
	case "bridges":
		return p.Bridges(ctx)
	case "catalog":
		return p.Catalog(ctx)
	case "bindings":
		list, _, err := p.mappings(ctx)
		return list, err
	case "bind":
		return p.Bind(ctx, req.Actor, req.Binding)
	}
	if len(validation.IsDNS1035Label(req.Name)) != 0 {
		return nil, fmt.Errorf("invalid service name")
	}
	switch action {
	case "detail":
		return p.View(ctx, req.Name)
	case "preview":
		return p.Preview(ctx, req.Name, req.Change)
	case "submit":
		return p.Submit(ctx, req.Name, req.Actor, req.Change)
	case "review":
		return p.Review(ctx, req.Name, req.Actor, req.Decision)
	case "publish":
		return p.Publish(ctx, req.Name, req.Actor, req.Change)
	default:
		return nil, fmt.Errorf("unknown operation")
	}
}
