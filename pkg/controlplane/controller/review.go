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
	"fmt"
	"slices"
	"strings"
	"time"
)

const reviewTTL = 30 * time.Minute

// Store submissions and decisions on the same resource as the policy. A
// decision and a new revision either win the same resourceVersion CAS or lose
// together. An undecided submission never changes the compiled policy.
type Review struct {
	ID        string        `json:"id"`
	Actor     string        `json:"actor"`
	Request   ChangeRequest `json:"request"`
	Submitted time.Time     `json:"submitted"`
	Expires   time.Time     `json:"expires"`
	State     string        `json:"state"`
	Decision  *Decision     `json:"decision,omitempty"`
	Decided   *time.Time    `json:"decided,omitempty"`
}

type Decision struct {
	ID       string `json:"id"`
	Reviewer string `json:"reviewer"`
	Actor    string `json:"actor"`
	Rollback bool   `json:"rollback"`
	Reason   string `json:"reason"`
	Approve  bool   `json:"approve"`
}

func (state PolicyState) HasIntent() bool {
	return state.Current.Number > 0 || state.Current.Number == 0 && len(state.Reviews) > 0 && fingerprint(state.Current.Policy) == fingerprint(Revision{}.Policy) && len(state.History) == 0 && state.Current.Digest == "" && (state.Current.Authority == "" || state.Current.Authority == "kubernetes")
}

func (r Review) pending(now time.Time) bool {
	return r.State == "Pending" && now.Before(r.Expires)
}

func (p *Platform) Submit(ctx context.Context, name, actor string, req ChangeRequest) (Review, error) {
	if err := req.validate(actor); err != nil {
		return Review{}, err
	}
	view, err := p.View(ctx, name)
	if err != nil {
		return Review{}, err
	}
	state := view.Policy
	now := p.now()
	for i := range state.Reviews {
		r := &state.Reviews[i]
		if r.Request.RequestID == req.RequestID {
			if r.Actor == actor && fingerprint(r.Request) == fingerprint(req) {
				return *r, nil
			}
			return Review{}, fmt.Errorf("requestId conflict")
		}
		if r.pending(now) {
			return Review{}, fmt.Errorf("pending review already exists")
		}
		if r.State == "Pending" {
			r.State = "Expired"
		}
	}
	for _, prior := range append(slices.Clone(state.History), state.Current) {
		if prior.RequestID == req.RequestID {
			return Review{}, fmt.Errorf("requestId already published")
		}
	}
	preview, err := p.checkedProposal(ctx, view, req)
	if err != nil {
		return Review{}, err
	}
	if preview.Digest != req.Digest {
		return Review{}, fmt.Errorf("preview changed before submission")
	}
	r := Review{Actor: actor, Request: req, Submitted: now, Expires: now.Add(reviewTTL), State: "Pending"}
	r.ID = fingerprint([]any{view.UID, r})
	state.Reviews = append(state.Reviews, r)
	if err = p.savePolicy(ctx, name, state); err != nil {
		return Review{}, err
	}
	return r, nil
}

func (state *PolicyState) decide(d Decision, now time.Time) (Review, error) {
	if d.Actor == d.Reviewer || strings.TrimSpace(d.Reviewer) == "" || strings.TrimSpace(d.Reason) == "" || len(d.Reason) > 500 || len(d.ID) != 64 {
		return Review{}, fmt.Errorf("an independent reviewer and a reason are required")
	}
	for i := range state.Reviews {
		r := &state.Reviews[i]
		if r.ID != d.ID {
			continue
		}
		if r.Actor != d.Actor || (r.Request.Rollback != nil) != d.Rollback {
			return Review{}, fmt.Errorf("review scope changed")
		}
		if r.Decision != nil && *r.Decision == d {
			return *r, nil
		}
		if !r.pending(now) || r.Decision != nil {
			return Review{}, fmt.Errorf("review has expired or was already decided")
		}
		r.Decided = &now
		r.Decision = &d
		r.State = "Rejected"
		if d.Approve {
			r.State = "Approved"
		}
		return *r, nil
	}
	return Review{}, fmt.Errorf("unknown review")
}

func (p *Platform) Review(ctx context.Context, name, reviewer string, d Decision) (Review, error) {
	d.Reviewer = reviewer
	view, err := p.View(ctx, name)
	if err != nil {
		return Review{}, err
	}
	state := view.Policy
	r, err := state.decide(d, p.now())
	if err != nil {
		return Review{}, err
	}
	if d.Approve {
		rev, err := p.publish(ctx, name, r.Actor, r.Request, &d)
		if err != nil {
			return Review{}, err
		}
		// Return the persisted decision timestamp, including on response retries.
		if rev.RequestID != r.Request.RequestID {
			return Review{}, fmt.Errorf("unexpected published request")
		}
		written, err := p.ReadPolicy(ctx, name, view.UID)
		if err != nil {
			return Review{}, err
		}
		for _, item := range written.Reviews {
			if item.ID == d.ID && item.Decision != nil && *item.Decision == d {
				return item, nil
			}
		}
		return Review{}, fmt.Errorf("approval receipt unavailable")
	}
	if err = p.savePolicy(ctx, name, state); err != nil {
		return Review{}, err
	}
	return r, nil
}
