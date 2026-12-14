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
	"testing"
	"time"

	"github.com/apache/dubbo-admin/pkg/controlplane/istio"
	"github.com/apache/dubbo-admin/pkg/controlplane/workload"
)

func TestIndependentApproval(t *testing.T) {
	p, ctx := newPlatform(), context.Background()
	now := time.Now().UTC()
	p.Now = func() time.Time { return now }
	registeredService(t, p, "blue")
	change := ChangeRequest{Policy: &istio.Policy{TimeoutMillis: 500}, Reason: "slow calls", RequestID: "first"}
	proposal, err := p.Preview(ctx, "blue", change)
	if err != nil {
		t.Fatal(err)
	}
	change.Digest = proposal.Digest
	submit := func() Review {
		t.Helper()
		r, err := p.Submit(ctx, "blue", "local:alice", change)
		if err != nil || r.State != "Pending" {
			t.Fatal(err, r)
		}
		return r
	}
	r := submit()
	if submit().ID != r.ID {
		t.Fatal("retry duplicated submission")
	}
	if err = p.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	v, err := p.View(ctx, "blue")
	if err != nil || v.Policy.Current.Number != 0 || v.Binding.Policy.TimeoutMillis != 0 {
		t.Fatal(err, v)
	}
	if _, err = p.Publish(ctx, "blue", r.Actor, change); err == nil {
		t.Fatal("bypassed pending review")
	}
	d := Decision{ID: r.ID, Actor: r.Actor, Reason: "confirmed", Approve: true}
	if _, err = p.Review(ctx, "blue", r.Actor, d); err == nil {
		t.Fatal("self approval")
	}
	d.Rollback = true
	if _, err = p.Review(ctx, "blue", "local:bob", d); err == nil {
		t.Fatal("forged scope")
	}
	d.Rollback = false
	now = now.Add(reviewTTL)
	if _, err = p.Review(ctx, "blue", "local:bob", d); err == nil {
		t.Fatal("late approval")
	}
	if _, err = p.Exchange(ctx, examplePod("blue-pod", "blue", "10.1.0.2", "v1", "kubernetes"), workload.Declaration{Application: "blue", Port: 50051, Ready: true, Started: true, Providers: []workload.Contract{inventory}}); err != nil {
		t.Fatal(err)
	}
	change.RequestID = "second"
	r = submit()
	d.ID = r.ID
	d.Approve = false
	if decision, err := p.Review(ctx, "blue", "local:bob", d); err != nil || decision.State != "Rejected" {
		t.Fatal(err, decision)
	}
	d.Approve = true
	if _, err = p.Review(ctx, "blue", "local:bob", d); err == nil {
		t.Fatal("overwrote rejection")
	}
	change.RequestID = "third"
	r = submit()
	d.ID = r.ID
	for i := 0; i < 2; i++ {
		decision, err := p.Review(ctx, "blue", "local:bob", d)
		if err != nil || decision.Decision == nil || decision.Decision.Reviewer != "local:bob" || decision.State != "Approved" {
			t.Fatal(err, decision)
		}
	}
	if err = p.ReconcileAll(ctx); err != nil {
		t.Fatal(err)
	}
	v, err = p.View(ctx, "blue")
	if err != nil || v.Policy.Current.Number != 1 || v.Policy.Current.Actor != r.Actor || v.Policy.Current.ApprovedBy != "local:bob" ||
		len(v.Policy.Reviews) != 3 || v.Policy.Reviews[0].State != "Expired" || v.Policy.Status.State != "Written" || v.Binding.Policy.TimeoutMillis != 500 {
		t.Fatal(err, v)
	}
}
