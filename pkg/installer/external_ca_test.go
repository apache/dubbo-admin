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
	"os"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestExternalCAOwnershipAndRotation(t *testing.T) {
	ctx := context.Background()
	if _, err := LoadOptions("kubernetes", "", []string{"istio.existingCACerts=true"}); err == nil {
		t.Fatal("must pre-create the Istio namespace")
	}
	f := flags{file: "../../docs/examples/platform-multicluster.yaml", profile: "multicluster", sets: []string{"istio.existingNamespace=true,istio.existingCACerts=true"}}
	sites, err := f.topology("install")
	if err != nil {
		t.Fatal(err)
	}
	root, err := keyPair{}.issue("enterprise", true)
	if err != nil {
		t.Fatal(err)
	}
	first, err := root.issue("site-a", true)
	if err != nil {
		t.Fatal(err)
	}
	second, err := root.issue("site-b", true)
	if err != nil {
		t.Fatal(err)
	}
	stage := func(index int, ca, signer keyPair, prior *installation) (installation, Secrets, error) {
		m, _, _ := newManager(t)
		o := sites[index].options
		next := installation{Current: o}
		anchors, issuer, err := m.roots(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := unstructured.NestedFieldNoCopy(issuer.Object, "data", "mesh.key"); ok || certificateStatus(issuer, time.Now()) != "Ready" {
			t.Fatal("unexpected mesh signing material")
		}
		s, err := m.siteCredentials(ctx, o, anchors)
		if err != nil || s.IntermediateKey != "" || s.Root != "" {
			t.Fatal("copied mesh signing key", err)
		}
		id := resourceID{"v1", "Secret", o.Istio.Namespace, "cacerts"}
		if err = m.useExternalCA(ctx, &next, prior, &s); err == nil {
			t.Fatal("missing Secret accepted")
		}
		obj := id.object()
		key, err := signer.private()
		if err != nil {
			t.Fatal(err)
		}
		obj.Object["data"] = map[string]any{"root-cert.pem": ca.certificate(), "ca-cert.pem": signer.certificate(), "ca-key.pem": key, "cert-chain.pem": signer.certificate()}
		if _, err = m.api(id).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		err = m.useExternalCA(ctx, &next, prior, &s)
		if err == nil && (s.Intermediate != signer.certificate() || next.MeshRoot == "" || s.IntermediateKey != "") {
			t.Fatal("bad public certificate material")
		}
		return next, s, err
	}
	a, certA, err := stage(0, root, first, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, certB, err := stage(1, root, second, nil)
	if err != nil || checkSiteTrust(a, b, certA.Intermediate, certB.Intermediate) != nil {
		t.Fatal("different issuers under shared root rejected", err)
	}
	if err := checkSiteTrust(a, b, certA.Intermediate, certA.Intermediate); err == nil {
		t.Fatal("shared issuer key accepted")
	}
	other, err := keyPair{}.issue("unrelated", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = stage(1, other, first, nil); err == nil {
		t.Fatal("broken chain accepted")
	}
	foreign, err := other.issue("site-b", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = stage(1, other, foreign, &b); err == nil {
		t.Fatal("uncoordinated root replacement")
	}
	if renewed, _, err := stage(1, root, first, &b); err != nil || renewed.MeshIssuer == b.MeshIssuer {
		t.Fatal("renewed intermediate rejected", err)
	}
	if path := os.Getenv("DUBBO_ISTIO_ARCHIVE"); path != "" {
		o := a.Current
		o.Istio.Archive = path
		objects, err := Render(ctx, o, certA)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, o := range objects {
			if o.GetKind() == "Secret" && o.GetName() == "cacerts" {
				t.Fatal("external CA must remain outside installation inventory")
			}
			if o.GetKind() == "Deployment" && o.GetName() == "istiod" {
				hash, _, _ := unstructured.NestedString(o.Object, "spec", "template", "metadata", "annotations", "platform.dubbo.apache.org/issuer")
				found = len(hash) == 64
			}
		}
		if !found {
			t.Fatal("missing issuer rollout marker")
		}
	}
}
