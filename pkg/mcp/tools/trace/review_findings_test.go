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

package trace

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The tests in this file cover the findings of the review of the trace
// diagnosis tools. Every test names the behaviour it protects.

// TestSearchKeepsTheNewestTracesWhenTheLimitIsReached protects the selection of
// the search result: the provider is asked for one trace more than the caller
// wants, and the newest trace must survive. An investigation of the most recent
// request must not lose it to an older one.
func TestSearchKeepsTheNewestTracesWhenTheLimitIsReached(t *testing.T) {
	older := jaegerTraceAt("older-trace", 1000)
	newer := jaegerTraceAt("newer-trace", 2000)
	result := summarizeJaegerTraces([]jaegerTrace{older, newer}, 1)
	if !result.Truncated {
		t.Fatal("expected the result to be marked as truncated")
	}
	if len(result.Traces) != 1 {
		t.Fatalf("unexpected number of traces: %#v", result.Traces)
	}
	if result.Traces[0].TraceID != "newer-trace" {
		t.Fatalf("expected the newest trace to survive, got %#v", result.Traces)
	}
}

// TestSearchOrdersTheResultAscending protects the display order: the oldest
// trace is listed first, even though the newest one is the one that survived
// the limit.
func TestSearchOrdersTheResultAscending(t *testing.T) {
	older := jaegerTraceAt("older-trace", 1000)
	newer := jaegerTraceAt("newer-trace", 2000)
	result := summarizeJaegerTraces([]jaegerTrace{older, newer}, 2)
	if len(result.Traces) != 2 {
		t.Fatalf("unexpected number of traces: %#v", result.Traces)
	}
	if result.Traces[0].TraceID != "older-trace" || result.Traces[1].TraceID != "newer-trace" {
		t.Fatalf("expected an ascending display order, got %#v", result.Traces)
	}
}

// TestSearchByTraceIDResolvesTheTraceWithoutForwardingTheIdentifier protects the
// combined semantics of the search arguments. The identifier must not reach the
// Jaeger search API: as soon as a trace id is present the backend switches to
// its tracesByIDs branch and stops applying the other predicates.
func TestSearchByTraceIDResolvesTheTraceWithoutForwardingTheIdentifier(t *testing.T) {
	var captured *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = r
		_, _ = w.Write([]byte(`{"data":[{"traceID":"` + testSearchTraceID + `","spans":[{"traceID":"` + testSearchTraceID + `","spanID":"01","operationName":"root","references":[],"startTime":2000000,"duration":3000,"tags":[{"key":"error","type":"string","value":"true"}],"logs":[],"processID":"p1"}],"processes":{"p1":{"serviceName":"shop-order","tags":[]}}}]}`))
	}))
	defer server.Close()

	provider := newSearchProvider(t, server.URL)
	result, err := provider.SearchTraces(context.Background(), TraceSearchQuery{
		Service: "shop-order",
		TraceID: testSearchTraceID,
		Tags:    map[string]string{"error": "true"},
		Limit:   17,
	})
	if err != nil {
		t.Fatal(err)
	}
	if captured == nil {
		t.Fatal("expected the provider to issue a request")
	}
	if captured.URL.Path != "/api/traces/"+testSearchTraceID {
		t.Fatalf("unexpected path %s", captured.URL.Path)
	}
	if captured.URL.Query().Get("traceID") != "" {
		t.Fatalf("the identifier must not be forwarded to the search API: %v", captured.URL.Query())
	}
	if len(result.Traces) != 1 || result.Total != 1 {
		t.Fatalf("unexpected search result: %#v", result)
	}
}

// TestSearchByTraceIDAppliesTheFiltersLocally protects the semantics of a
// combined search: a trace that does not match the requested conditions is not
// part of the result, even when its identifier was given.
func TestSearchByTraceIDAppliesTheFiltersLocally(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"traceID":"` + testSearchTraceID + `","spans":[{"traceID":"` + testSearchTraceID + `","spanID":"01","operationName":"root","references":[],"startTime":2000000,"duration":3000,"tags":[],"logs":[],"processID":"p1"}],"processes":{"p1":{"serviceName":"shop-order","tags":[]}}}]}`))
	}))
	defer server.Close()

	provider := newSearchProvider(t, server.URL)
	result, err := provider.SearchTraces(context.Background(), TraceSearchQuery{
		Service: "shop-order",
		TraceID: testSearchTraceID,
		Tags:    map[string]string{"error": "true"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Traces) != 0 || result.Total != 0 {
		t.Fatalf("expected the filter to exclude the trace: %#v", result)
	}
}

// TestCriticalPathFollowsTheSerialContribution protects the critical path of a
// serial request: the span that consumes the most time determines the latency,
// even when it does not finish last.
func TestCriticalPathFollowsTheSerialContribution(t *testing.T) {
	// The root waits for two children that run one after another. The first one
	// consumes 90 of the 100 milliseconds.
	trace := &Trace{
		TraceID: testTraceID,
		Spans: []Span{
			spanAt(0, "01", "", "frontend", "root", 100000),
			spanAt(0, "02", "01", "order-service", "long-branch", 90000),
			spanAt(90000, "03", "01", "payment-service", "short-branch", 10000),
		},
	}
	analysis := BuildTraceAnalysis(trace)
	if len(analysis.CriticalPath) != 2 {
		t.Fatalf("unexpected critical path: %#v", analysis.CriticalPath)
	}
	if analysis.CriticalPath[1].SpanID != "02" {
		t.Fatalf("expected the branch with the largest serial contribution to be followed: %#v", analysis.CriticalPath)
	}
	// The second child runs one after another instead of in parallel, so it adds
	// to the latency of the root and belongs to the critical path as well.
	marked := map[string]bool{}
	for _, slow := range analysis.SlowSpans {
		marked[slow.SpanID] = slow.OnCriticalPath
	}
	if !marked["02"] || !marked["03"] {
		t.Fatalf("expected both serial branches to be on the critical path: %#v", analysis.SlowSpans)
	}
}

// TestFollowsFromSpanIsNotCountedAsBlockingTime protects the reference
// semantics: a span that only follows the request does not make the request
// wait for it.
func TestFollowsFromSpanIsNotCountedAsBlockingTime(t *testing.T) {
	trace := &Trace{
		TraceID: testTraceID,
		Spans: []Span{
			spanAt(0, "01", "", "frontend", "root", 100000),
			spanAt(10000, "02", "01", "background-worker", "tick", 900000),
		},
	}
	trace.Spans[1].ParentRelation = relationFollowsFrom
	analysis := BuildTraceAnalysis(trace)
	if analysis.CriticalPath[0].WaitMicros != 0 {
		t.Fatalf("expected the root not to wait for the background span: %#v", analysis.CriticalPath[0])
	}
	for _, entry := range analysis.CriticalPath {
		if entry.SpanID == "02" {
			t.Fatalf("expected the background span to stay off the critical path: %#v", analysis.CriticalPath)
		}
	}
}

// TestParentLinkKeepsTheReferenceType protects the normalization of the
// reference: the relation type has to survive it.
func TestParentLinkKeepsTheReferenceType(t *testing.T) {
	parent, relation := parentLink([]jaegerReference{{RefType: "CHILD_OF", SpanID: "01"}})
	if parent != "01" || relation != relationChildOf {
		t.Fatalf("unexpected child_of link: %q %q", parent, relation)
	}
	parent, relation = parentLink([]jaegerReference{{RefType: "FOLLOWS_FROM", SpanID: "02"}})
	if parent != "02" || relation != relationFollowsFrom {
		t.Fatalf("unexpected follows_from link: %q %q", parent, relation)
	}
	parent, relation = parentLink(nil)
	if parent != "" || relation != "" {
		t.Fatalf("unexpected empty link: %q %q", parent, relation)
	}
}

// TestRecoveredFailureDoesNotExplainTheCaller protects the root cause
// attribution: an operation that recovered from its own failure did not pass
// that failure on.
func TestRecoveredFailureDoesNotExplainTheCaller(t *testing.T) {
	// The retry operation succeeded, so its failed first attempt does not explain
	// the failure of the request, which failed for its own reason afterwards.
	trace := &Trace{
		TraceID: testTraceID,
		Spans: []Span{
			spanAt(0, "01", "", "frontend", "request", 100000),
			spanAt(10000, "02", "01", "order-service", "retry-operation", 80000),
			spanAt(20000, "03", "02", "payment-service", "first-attempt", 30000),
			spanAt(50000, "04", "02", "payment-service", "second-attempt", 30000),
		},
	}
	trace.Spans[0].Error = true
	trace.Spans[0].Status = "ERROR"
	trace.Spans[0].Attributes = map[string]string{"error.type": "SerializationError"}
	trace.Spans[2].Error = true
	trace.Spans[2].Status = "ERROR"
	trace.Spans[2].Attributes = map[string]string{"error.type": "TransientTimeout"}

	analysis := BuildTraceAnalysis(trace)
	var requestSpan *ErrorSpan
	for i := range analysis.ErrorSpans {
		if analysis.ErrorSpans[i].SpanID == "01" {
			requestSpan = &analysis.ErrorSpans[i]
		}
	}
	if requestSpan == nil {
		t.Fatalf("expected the failed request to be reported: %#v", analysis.ErrorSpans)
	}
	if !requestSpan.RootCause {
		t.Fatalf("expected the request to stay an independent failure candidate: %#v", analysis.ErrorSpans)
	}
	if strings.Contains(analysis.Summary, "root cause: payment-service/first-attempt") {
		t.Fatalf("expected the recovered attempt to not be asserted as the root cause: %q", analysis.Summary)
	}
	if !strings.Contains(analysis.Summary, "frontend/request ERROR SerializationError") {
		t.Fatalf("expected the summary to name the request: %q", analysis.Summary)
	}
}

// TestDiagnosticAttributesSurviveTheAttributeLimit protects the diagnostic
// attributes: they carry the error classification and the generative AI facts,
// so they must survive the attribute limit even when the provider reported many
// more tags.
func TestDiagnosticAttributesSurviveTheAttributeLimit(t *testing.T) {
	tags := make([]jaegerKeyValue, 0, maxSpanAttributes+3)
	for i := 0; i < maxSpanAttributes; i++ {
		tags = append(tags, jaegerKeyValue{Key: fmt.Sprintf("noise.%d", i), Type: "string", Value: "x"})
	}
	tags = append(tags,
		jaegerKeyValue{Key: "gen_ai.operation.name", Type: "string", Value: "chat"},
		jaegerKeyValue{Key: "gen_ai.usage.input_tokens", Type: "int64", Value: 42},
		jaegerKeyValue{Key: "error.type", Type: "string", Value: "timeout"},
	)
	attributes, truncated := normalizeKeyValues(tags, maxSpanAttributes)
	if !truncated {
		t.Fatal("expected the truncation to be reported")
	}
	if attributes["error.type"] != "timeout" {
		t.Fatalf("expected the error type to survive the limit: %#v", attributes)
	}
	if attributes["gen_ai.operation.name"] != "chat" {
		t.Fatalf("expected the generative AI operation to survive the limit: %#v", attributes)
	}
	if attributes["gen_ai.usage.input_tokens"] != "42" {
		t.Fatalf("expected the token usage to survive the limit: %#v", attributes)
	}
}

// TestClippedSpanListDoesNotNameARootCause protects the verdict against
// incomplete data: when the span list was clipped, the deepest failure that
// survived the clip is not necessarily the origin of the error.
func TestClippedSpanListDoesNotNameARootCause(t *testing.T) {
	trace := &Trace{
		TraceID: testTraceID,
		Spans: []Span{
			spanAt(0, "01", "", "frontend", "root", 100000),
			spanAt(10000, "02", "01", "payment-service", "child", 50000),
		},
		SpansTruncated: true,
	}
	trace.Spans[0].Error = true
	trace.Spans[0].Status = "ERROR"
	analysis := BuildTraceAnalysis(trace)
	if !analysis.SpansTruncated {
		t.Fatal("expected the analysis to report the clipped span list")
	}
	for _, span := range analysis.ErrorSpans {
		if span.RootCause {
			t.Fatalf("expected no root cause to be named for a clipped trace: %#v", analysis.ErrorSpans)
		}
	}
	if !strings.Contains(analysis.Summary, "root cause undetermined") {
		t.Fatalf("expected the summary to qualify the verdict: %q", analysis.Summary)
	}
}

// jaegerTraceAt builds a minimal raw trace with a single span.
func jaegerTraceAt(traceID string, startTime int64) jaegerTrace {
	return jaegerTrace{
		TraceID: traceID,
		Spans: []jaegerSpan{{
			TraceID:       traceID,
			SpanID:        "01",
			OperationName: "root",
			StartTime:     startTime,
			Duration:      1000,
			ProcessID:     "p1",
		}},
		Processes: map[string]jaegerProcess{"p1": {ServiceName: "shop-order"}},
	}
}
