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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	observabilitycfg "github.com/apache/dubbo-admin/pkg/config/observability"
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
	if len(result.Traces) != 1 || result.Returned != 1 {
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
	if len(result.Traces) != 0 || result.Returned != 0 {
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
//
// The implemented rule treats an explicitly successful span (status OK) as a
// recovery boundary. An unmarked span (status UNSET) is a pass-through and the
// search descends through it; see TestUnmarkedIntermediateDoesNotHideTheFailingDescendant.
func TestRecoveredFailureDoesNotExplainTheCaller(t *testing.T) {
	// The retry operation completed successfully, so its failed first attempt does
	// not explain the failure of the request, which failed for its own reason
	// afterwards.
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
	// The retry as a whole is explicitly successful: it recovered the first
	// attempt, so it is a recovery boundary for the root cause search.
	trace.Spans[1].Status = "OK"
	trace.Spans[2].Error = true
	trace.Spans[2].Status = "ERROR"
	trace.Spans[2].Attributes = map[string]string{"error.type": "TransientTimeout"}

	analysis := BuildTraceAnalysis(trace)
	var requestSpan, attemptSpan *ErrorSpan
	for i := range analysis.ErrorSpans {
		switch analysis.ErrorSpans[i].SpanID {
		case "01":
			requestSpan = &analysis.ErrorSpans[i]
		case "03":
			attemptSpan = &analysis.ErrorSpans[i]
		}
	}
	if requestSpan == nil {
		t.Fatalf("expected the failed request to be reported: %#v", analysis.ErrorSpans)
	}
	if !requestSpan.RootCause {
		t.Fatalf("expected the request to stay an independent failure candidate: %#v", analysis.ErrorSpans)
	}
	if attemptSpan == nil || !attemptSpan.RootCause {
		t.Fatalf("expected the recovered attempt to stay an independent candidate: %#v", analysis.ErrorSpans)
	}
	if strings.Contains(analysis.Summary, "root cause: payment-service/first-attempt") {
		t.Fatalf("expected the recovered attempt to not be asserted as the sole root cause: %q", analysis.Summary)
	}
	if !strings.Contains(analysis.Summary, "frontend/request ERROR SerializationError") {
		t.Fatalf("expected the summary to name the request: %q", analysis.Summary)
	}
}

// TestUnmarkedIntermediateDoesNotHideTheFailingDescendant protects the recursive
// root cause search: an intermediate span that carries no status is a
// pass-through, so the failed leaf beneath it is still found. Without the
// recursion the failed parent would be reported as a second candidate.
func TestUnmarkedIntermediateDoesNotHideTheFailingDescendant(t *testing.T) {
	trace := &Trace{
		TraceID: testTraceID,
		Spans: []Span{
			spanAt(0, "01", "", "frontend", "request", 100000),
			spanAt(10000, "02", "01", "order-service", "dispatch", 80000),
			spanAt(20000, "03", "02", "payment-service", "charge", 50000),
		},
	}
	trace.Spans[0].Error = true
	trace.Spans[0].Status = "ERROR"
	trace.Spans[0].Attributes = map[string]string{"error.type": "SerializationError"}
	// The intermediate span is neither failed nor explicitly successful, so it
	// must not stop the search.
	trace.Spans[2].Error = true
	trace.Spans[2].Status = "ERROR"
	trace.Spans[2].Attributes = map[string]string{"error.type": "TransientTimeout"}

	analysis := BuildTraceAnalysis(trace)
	candidates := make([]ErrorSpan, 0, len(analysis.ErrorSpans))
	for _, span := range analysis.ErrorSpans {
		if span.RootCause {
			candidates = append(candidates, span)
		}
	}
	if len(candidates) != 1 {
		t.Fatalf("expected a single root cause through the unmarked intermediate, got %#v", analysis.ErrorSpans)
	}
	if candidates[0].SpanID != "03" {
		t.Fatalf("expected the failed leaf to be the root cause: %#v", candidates)
	}
	if !strings.Contains(analysis.Summary, "root cause: payment-service/charge ERROR TransientTimeout") {
		t.Fatalf("unexpected summary: %q", analysis.Summary)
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

// TestNormalizeKeyValuesDropsGenAIContentAttributes protects the Opt-In content
// attributes: prompts, completions and tool payloads may embed PII, so
// normalization must drop them entirely instead of retaining them ahead of the
// attribute budget. Non-content generative AI metadata still survives the limit.
func TestNormalizeKeyValuesDropsGenAIContentAttributes(t *testing.T) {
	tags := []jaegerKeyValue{
		{Key: "gen_ai.input.messages", Type: "string", Value: "secret prompt"},
		{Key: "gen_ai.output.messages", Type: "string", Value: "secret answer"},
		{Key: "gen_ai.tool.call.arguments", Type: "string", Value: "secret argument"},
		{Key: " GEN_AI.Tool.Call.Result ", Type: "string", Value: "secret result"},
	}
	for i := 0; i < maxSpanAttributes+8; i++ {
		tags = append(tags, jaegerKeyValue{Key: fmt.Sprintf("noise.%d", i), Type: "string", Value: "x"})
	}
	tags = append(tags,
		jaegerKeyValue{Key: "gen_ai.operation.name", Type: "string", Value: "chat"},
		jaegerKeyValue{Key: "gen_ai.usage.input_tokens", Type: "int64", Value: 42},
	)
	attributes, truncated := normalizeKeyValues(tags, maxSpanAttributes)
	if !truncated {
		t.Fatal("expected the truncation to be reported")
	}
	if attributes["gen_ai.operation.name"] != "chat" || attributes["gen_ai.usage.input_tokens"] != "42" {
		t.Fatalf("expected the metadata attributes to survive the limit: %#v", attributes)
	}
	for key := range attributes {
		if isGenAIContentAttributeKey(key) {
			t.Fatalf("expected the content attribute %q to be dropped: %#v", key, attributes)
		}
	}
	encoded, err := json.Marshal(attributes)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret prompt", "secret answer", "secret argument", "secret result"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("expected the content value to be dropped, got %s", encoded)
		}
	}
}

// TestJaegerTraceDetailDropsGenAIContentAttributes protects the get_trace_by_id
// tool: provider tags become the returned span attributes, so the Opt-In content
// attributes must not appear in the encoded trace even when the span carries far
// more attributes than the budget allows. The case-insensitive key match keeps a
// provider from slipping a prompt or a tool payload past the filter.
func TestJaegerTraceDetailDropsGenAIContentAttributes(t *testing.T) {
	tags := []jaegerKeyValue{
		{Key: "gen_ai.input.messages", Type: "string", Value: "secret prompt"},
		{Key: "gen_ai.output.messages", Type: "string", Value: "secret answer"},
		{Key: "gen_ai.tool.call.arguments", Type: "string", Value: "secret argument"},
		{Key: " GEN_AI.Tool.Call.Result ", Type: "string", Value: "secret result"},
	}
	for i := 0; i < maxSpanAttributes+8; i++ {
		tags = append(tags, jaegerKeyValue{Key: fmt.Sprintf("noise.%d", i), Type: "string", Value: "x"})
	}
	tags = append(tags, jaegerKeyValue{Key: "gen_ai.operation.name", Type: "string", Value: "chat"})
	encodedTags, err := json.Marshal(tags)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"traceID":"` + testTraceID + `","spans":[{"traceID":"` + testTraceID + `","spanID":"01","operationName":"chat","references":[],"startTime":1000000,"duration":5000,"tags":` + string(encodedTags) + `,"logs":[],"processID":"p1"}],"processes":{"p1":{"serviceName":"dubbo-admin-sre-agent","tags":[{"key":"gen_ai.input.messages","type":"string","value":"secret process prompt"}]}}}]}`))
	}))
	defer server.Close()
	provider, err := newJaegerProvider(observabilitycfg.TraceProviderConfig{Name: "jaeger-main", Type: observabilitycfg.TraceProviderJaeger, Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	trace, err := provider.GetTraceByID(context.Background(), testTraceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(trace.Spans) != 1 {
		t.Fatalf("unexpected spans: %#v", trace.Spans)
	}
	if trace.Spans[0].Attributes["gen_ai.operation.name"] != "chat" {
		t.Fatalf("expected the metadata attribute to be returned: %#v", trace.Spans[0].Attributes)
	}
	encoded, err := json.Marshal(trace)
	if err != nil {
		t.Fatal(err)
	}
	payload := string(encoded)
	for _, forbidden := range []string{
		"gen_ai.input.messages", "gen_ai.output.messages",
		"gen_ai.tool.call.arguments", "gen_ai.tool.call.result",
		"secret prompt", "secret answer", "secret argument", "secret result", "secret process prompt",
	} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("expected %q to be absent from the trace detail, got %s", forbidden, payload)
		}
	}
}

// TestNormalizeKeyValuesDropsNonWhitelistedGenAIAttributes protects the GenAI
// whitelist: only recognized non-content attributes may survive normalization.
// Legacy prompt/completion keys, system instructions, tool definitions and unknown
// gen_ai.* attributes are dropped before the budget is applied, so they neither
// leak their values nor take space from the diagnostic attributes.
func TestNormalizeKeyValuesDropsNonWhitelistedGenAIAttributes(t *testing.T) {
	nonWhitelisted := []jaegerKeyValue{
		{Key: "gen_ai.system_instructions", Type: "string", Value: "secret system instructions"},
		{Key: "gen_ai.tool.definitions", Type: "string", Value: "secret tool definitions"},
		{Key: "gen_ai.prompt.0.content", Type: "string", Value: "secret legacy prompt"},
		{Key: "gen_ai.completion.0.content", Type: "string", Value: "secret legacy completion"},
		{Key: "gen_ai.unknown.future", Type: "string", Value: "secret unknown"},
		{Key: " GEN_AI.Tool.Definitions ", Type: "string", Value: "secret padded tool definitions"},
	}
	tags := make([]jaegerKeyValue, 0, maxSpanAttributes+len(nonWhitelisted)+4)
	tags = append(tags, nonWhitelisted...)
	for i := 0; i < maxSpanAttributes+4; i++ {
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
	if attributes["gen_ai.operation.name"] != "chat" || attributes["gen_ai.usage.input_tokens"] != "42" || attributes["error.type"] != "timeout" {
		t.Fatalf("expected the whitelisted metadata and diagnostic attributes to survive the limit: %#v", attributes)
	}
	for key := range attributes {
		if isGenAIAttributeKey(key) && !isRetainedGenAIAttributeKey(key) {
			t.Fatalf("expected non-whitelisted gen_ai attribute %q to be dropped: %#v", key, attributes)
		}
	}
	encoded, err := json.Marshal(attributes)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{
		"secret system instructions", "secret tool definitions",
		"secret legacy prompt", "secret legacy completion", "secret unknown",
		"secret padded tool definitions",
	} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("expected the secret value to be dropped, got %s", encoded)
		}
	}

	// Non-gen_ai attributes keep their existing behavior and are not touched by
	// the whitelist.
	preserved, _ := normalizeKeyValues([]jaegerKeyValue{
		{Key: "rpc.system", Type: "string", Value: "apache_dubbo"},
		{Key: "gen_ai.system_instructions", Type: "string", Value: "secret"},
		{Key: "gen_ai.operation.name", Type: "string", Value: "chat"},
	}, maxSpanAttributes)
	if preserved["rpc.system"] != "apache_dubbo" || preserved["gen_ai.operation.name"] != "chat" {
		t.Fatalf("expected non-gen_ai and whitelisted attributes to be preserved: %#v", preserved)
	}
	if _, ok := preserved["gen_ai.system_instructions"]; ok {
		t.Fatalf("expected the non-whitelisted attribute to be dropped: %#v", preserved)
	}
}

// TestJaegerTraceDetailDropsNonWhitelistedGenAIOnSpansAndEvents protects the
// complete get_trace_by_id filter: the same whitelist has to apply to span tags
// and to span event (log) fields. None of the dropped keys or values may appear
// in the encoded trace.
func TestJaegerTraceDetailDropsNonWhitelistedGenAIOnSpansAndEvents(t *testing.T) {
	forbiddenKeys := []string{
		"gen_ai.system_instructions",
		"gen_ai.tool.definitions",
		"gen_ai.prompt.0.content",
		"gen_ai.completion.0.content",
		"gen_ai.unknown.future",
	}
	secrets := []string{
		"secret system instructions",
		"secret tool definitions",
		"secret legacy prompt",
		"secret legacy completion",
		"secret unknown",
	}
	spanTags := make([]jaegerKeyValue, 0, len(forbiddenKeys)+3)
	for i, key := range forbiddenKeys {
		spanTags = append(spanTags, jaegerKeyValue{Key: key, Type: "string", Value: secrets[i]})
	}
	spanTags = append(spanTags,
		jaegerKeyValue{Key: "gen_ai.operation.name", Type: "string", Value: "chat"},
		jaegerKeyValue{Key: "gen_ai.usage.input_tokens", Type: "int64", Value: 42},
		jaegerKeyValue{Key: "rpc.system", Type: "string", Value: "apache_dubbo"},
	)
	eventFields := make([]jaegerKeyValue, 0, len(forbiddenKeys)+2)
	for i, key := range forbiddenKeys {
		eventFields = append(eventFields, jaegerKeyValue{Key: key, Type: "string", Value: "event " + secrets[i]})
	}
	eventFields = append(eventFields,
		jaegerKeyValue{Key: "gen_ai.tool.name", Type: "string", Value: "search_logs"},
		jaegerKeyValue{Key: "exception.type", Type: "string", Value: "java.lang.IllegalStateException"},
	)
	processTags := []jaegerKeyValue{
		{Key: "gen_ai.system_instructions", Type: "string", Value: "secret process system instructions"},
		{Key: "gen_ai.operation.name", Type: "string", Value: "invoke_agent"},
		{Key: "host.name", Type: "string", Value: "agent-1"},
	}
	encodedSpanTags, err := json.Marshal(spanTags)
	if err != nil {
		t.Fatal(err)
	}
	encodedEventFields, err := json.Marshal(eventFields)
	if err != nil {
		t.Fatal(err)
	}
	encodedProcessTags, err := json.Marshal(processTags)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"traceID":"` + testTraceID + `","spans":[{"traceID":"` + testTraceID + `","spanID":"01","operationName":"chat","references":[],"startTime":1000000,"duration":5000,"tags":` + string(encodedSpanTags) + `,"logs":[{"timestamp":1000000,"fields":` + string(encodedEventFields) + `}],"processID":"p1"}],"processes":{"p1":{"serviceName":"dubbo-admin-sre-agent","tags":` + string(encodedProcessTags) + `}}}]}`))
	}))
	defer server.Close()
	provider, err := newJaegerProvider(observabilitycfg.TraceProviderConfig{Name: "jaeger-main", Type: observabilitycfg.TraceProviderJaeger, Endpoint: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	trace, err := provider.GetTraceByID(context.Background(), testTraceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(trace.Spans) != 1 || len(trace.Spans[0].Events) != 1 {
		t.Fatalf("unexpected trace shape: %#v", trace.Spans)
	}
	spanAttributes := trace.Spans[0].Attributes
	if spanAttributes["gen_ai.operation.name"] != "chat" || spanAttributes["gen_ai.usage.input_tokens"] != "42" || spanAttributes["rpc.system"] != "apache_dubbo" {
		t.Fatalf("expected whitelisted and non-gen_ai span attributes to be preserved: %#v", spanAttributes)
	}
	if spanAttributes["process.gen_ai.operation.name"] != "invoke_agent" || spanAttributes["process.host.name"] != "agent-1" {
		t.Fatalf("expected whitelisted and non-gen_ai process attributes to be preserved: %#v", spanAttributes)
	}
	eventAttributes := trace.Spans[0].Events[0].Attributes
	if eventAttributes["gen_ai.tool.name"] != "search_logs" || eventAttributes["exception.type"] != "java.lang.IllegalStateException" {
		t.Fatalf("expected whitelisted and non-gen_ai event attributes to be preserved: %#v", eventAttributes)
	}
	for _, key := range forbiddenKeys {
		if _, ok := spanAttributes[key]; ok {
			t.Fatalf("expected span attribute %q to be dropped: %#v", key, spanAttributes)
		}
		if _, ok := eventAttributes[key]; ok {
			t.Fatalf("expected event attribute %q to be dropped: %#v", key, eventAttributes)
		}
	}
	encoded, err := json.Marshal(trace)
	if err != nil {
		t.Fatal(err)
	}
	payload := string(encoded)
	for _, forbidden := range append(append([]string{}, forbiddenKeys...), secrets...) {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("expected %q to be absent from the trace detail, got %s", forbidden, payload)
		}
	}
	if strings.Contains(payload, "event secret ") || strings.Contains(payload, "secret process system instructions") {
		t.Fatalf("expected dropped event/process values to be absent from the trace detail, got %s", payload)
	}
}

// TestDroppedUnknownGenAIAttributePreservesClassification protects the detection
// behavior while the whitelist drops the attribute value: a raw span with only an
// unrecognized gen_ai.* key still produces a genai trace summary and a GenAI
// analysis marker, without returning the key or its value.
func TestDroppedUnknownGenAIAttributePreservesClassification(t *testing.T) {
	raw := jaegerTrace{
		TraceID: testSearchTraceID,
		Spans: []jaegerSpan{{
			TraceID:       testSearchTraceID,
			SpanID:        "01",
			OperationName: "invoke_agent",
			StartTime:     2000000,
			Duration:      40000,
			Tags: []jaegerKeyValue{
				{Key: "gen_ai.system_instructions", Type: "string", Value: "secret instructions"},
				{Key: "gen_ai.unknown.future", Type: "string", Value: "secret unknown"},
			},
			ProcessID: "p1",
		}},
		Processes: map[string]jaegerProcess{"p1": {ServiceName: "dubbo-admin-sre-agent"}},
	}
	summary, _ := summarizeJaegerTrace(raw)
	if summary.TraceKind != "genai" {
		t.Fatalf("expected the raw gen_ai tags to keep the genai trace kind, got %#v", summary)
	}
	normalized := normalizeJaegerTrace(raw)
	if _, ok := normalized.Spans[0].Attributes["gen_ai.unknown.future"]; ok {
		t.Fatalf("expected the unknown gen_ai attribute to be dropped: %#v", normalized.Spans[0].Attributes)
	}
	analysis := BuildTraceAnalysis(normalized)
	if analysis.GenAI == nil || !analysis.GenAI.Present {
		t.Fatalf("expected the dropped unknown attribute to preserve GenAI classification: %#v", analysis.GenAI)
	}
	if !HasGenAIAttributes(map[string]string{"gen_ai.unknown.future": "secret"}) {
		t.Fatal("expected prefix based GenAI detection to keep recognizing unknown gen_ai attributes")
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

// TestSpanHasTagsMatchesLargeNumericTag protects the tag filter against the
// scientific notation formatting: a JSON number above 1e6 is rendered with an
// exponent, so a decimal filter has to compare the values numerically instead
// of comparing the human readable strings.
func TestSpanHasTagsMatchesLargeNumericTag(t *testing.T) {
	tags := []jaegerKeyValue{
		{Key: "bytes", Type: "number", Value: 1500000.0},
		{Key: "ratio", Type: "number", Value: 1500000.5},
		{Key: "small", Type: "number", Value: 0.5},
		{Key: "method", Type: "string", Value: "GET"},
	}
	if !spanHasTags(tags, map[string]string{"bytes": "1500000"}) {
		t.Fatalf("expected the large integer tag to match: %#v", tags)
	}
	if !spanHasTags(tags, map[string]string{"ratio": "1500000.5"}) {
		t.Fatalf("expected the large fractional tag to match: %#v", tags)
	}
	if !spanHasTags(tags, map[string]string{"small": "0.5"}) {
		t.Fatalf("expected the fractional tag to match: %#v", tags)
	}
	if !spanHasTags(tags, map[string]string{"method": "GET"}) {
		t.Fatalf("expected the string tag to match: %#v", tags)
	}
	if spanHasTags(tags, map[string]string{"bytes": "1500001"}) {
		t.Fatal("expected a different numeric value not to match")
	}
}

// TestNormalizeJaegerTraceReportsOrphanAsRoot protects the root identification of
// the detail lookup: when the parent of a span was dropped from the retained
// span list, the orphan has to be reported as a root, the same way the search
// summary and the analyzer treat it.
func TestNormalizeJaegerTraceReportsOrphanAsRoot(t *testing.T) {
	input := jaegerTrace{
		TraceID: testTraceID,
		Spans: []jaegerSpan{{
			SpanID:        "02",
			OperationName: "orphan",
			References:    []jaegerReference{{RefType: "CHILD_OF", SpanID: "missing"}},
			StartTime:     1000000,
			Duration:      1000,
			ProcessID:     "p1",
		}},
		Processes: map[string]jaegerProcess{"p1": {ServiceName: "shop-order"}},
	}
	result := normalizeJaegerTrace(input)
	if len(result.RootSpanIDs) != 1 || result.RootSpanIDs[0] != "02" {
		t.Fatalf("expected the orphan to be listed as a root: %#v", result.RootSpanIDs)
	}
}

// TestBuildAnalysisTreeTreatsMissingParentAsRoot locks the analyzer side of the
// shared root rule: a span without a resolvable parent stays a root node of the
// forest.
func TestBuildAnalysisTreeTreatsMissingParentAsRoot(t *testing.T) {
	nodes := buildAnalysisTree([]Span{
		spanAt(0, "01", "", "frontend", "root", 100000),
		spanAt(10000, "02", "missing", "order-service", "orphan", 40000),
	})
	byID := map[string]*analysisSpan{}
	for _, node := range nodes {
		byID[node.span.SpanID] = node
	}
	if byID["01"].parent != nil {
		t.Fatalf("expected the span without references to stay a root node: %#v", byID["01"])
	}
	if byID["02"].parent != nil {
		t.Fatalf("expected the orphan to stay a root node: %#v", byID["02"])
	}
}

// TestBuildTraceSearchQueryRejectsOverflowingMinDuration protects the duration
// filter: a millisecond count far above the representable range overflows the
// duration multiplication into a negative value, which the query builder drops
// silently. The count stays a positive int64, so it reaches the multiplication
// instead of being rejected by the negative check.
func TestBuildTraceSearchQueryRejectsOverflowingMinDuration(t *testing.T) {
	_, err := buildTraceSearchQuery(map[string]any{
		"service":       "shop-order",
		"minDurationMs": float64(10_000_000_000_000_000),
	})
	if err == nil {
		t.Fatal("expected the overflowing duration to be rejected")
	}
}

// TestBuildTraceSearchQueryServiceIsOptionalWithTraceID protects the lookup by
// identifier: the service anchor is a filter then, not a required argument.
func TestBuildTraceSearchQueryServiceIsOptionalWithTraceID(t *testing.T) {
	query, err := buildTraceSearchQuery(map[string]any{"traceId": testSearchTraceID})
	if err != nil {
		t.Fatal(err)
	}
	if query.TraceID != testSearchTraceID || query.Service != "" {
		t.Fatalf("unexpected query: %#v", query)
	}
}

// TestMatchesTraceSearchEmptyServiceMatchesAnySpan protects the local filter:
// with no service predicate the resolved trace matches regardless of its
// service names.
func TestMatchesTraceSearchEmptyServiceMatchesAnySpan(t *testing.T) {
	raw := jaegerTraceAt(testSearchTraceID, 2000000)
	summary, startMicros := summarizeJaegerTrace(raw)
	if !matchesTraceSearch(summary, startMicros, raw, TraceSearchQuery{TraceID: testSearchTraceID}) {
		t.Fatal("expected an empty service filter to match any trace")
	}
}

// TestSearchByTraceIDWorksWithoutService protects the provider path: resolving
// a trace by identifier must not require a service anchor.
func TestSearchByTraceIDWorksWithoutService(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"traceID":"` + testSearchTraceID + `","spans":[{"traceID":"` + testSearchTraceID + `","spanID":"01","operationName":"root","references":[],"startTime":2000000,"duration":3000,"tags":[],"logs":[],"processID":"p1"}],"processes":{"p1":{"serviceName":"shop-order","tags":[]}}}]}`))
	}))
	defer server.Close()

	provider := newSearchProvider(t, server.URL)
	result, err := provider.SearchTraces(context.Background(), TraceSearchQuery{TraceID: testSearchTraceID})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Traces) != 1 || result.Returned != 1 {
		t.Fatalf("unexpected search result: %#v", result)
	}
}

// TestAnalyzeTraceTrimsTraceID protects the argument handling of analyze_trace:
// a trace identifier padded with spaces has to be trimmed, the same way the
// search tool treats the same parameter.
func TestAnalyzeTraceTrimsTraceID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(traceToolTestPayload))
	}))
	defer server.Close()

	result, err := AnalyzeTrace(newTraceToolTestContext(server.URL), map[string]any{"traceId": "  " + testSearchTraceID + "  "})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error result: %s", result.Content[0].Text)
	}
	var payload TraceAnalysis
	if err := json.Unmarshal([]byte(result.Content[0].Text), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.TraceID != testSearchTraceID {
		t.Fatalf("unexpected trace id: %#v", payload)
	}
}

// TestBuildDependencyEdgesSkipsFollowsFromRelations protects the dependency
// graph: a follows_from link is a non-blocking causal hint, so its cross-service
// child must not be counted as caller latency.
func TestBuildDependencyEdgesSkipsFollowsFromRelations(t *testing.T) {
	trace := &Trace{
		TraceID: testTraceID,
		Spans: []Span{
			spanAt(0, "01", "", "frontend", "root", 100000),
			spanAt(10000, "02", "01", "background-worker", "tick", 900000),
		},
	}
	trace.Spans[1].ParentRelation = relationFollowsFrom
	analysis := BuildTraceAnalysis(trace)
	if len(analysis.Dependencies) != 0 {
		t.Fatalf("expected the follows_from span not to become a dependency edge: %#v", analysis.Dependencies)
	}
}

// traceFilterFixture is the trace from the review finding: checkout/pay succeeds
// and its child inventory/reserve fails. The service, operation and error tag of
// a combined filter are spread over two spans, so no single span satisfies all
// three conditions.
func traceFilterFixture() jaegerTrace {
	return jaegerTrace{
		TraceID: testSearchTraceID,
		Spans: []jaegerSpan{
			{
				TraceID:       testSearchTraceID,
				SpanID:        "01",
				OperationName: "pay",
				StartTime:     2000000,
				Duration:      100000,
				ProcessID:     "p1",
			},
			{
				TraceID:       testSearchTraceID,
				SpanID:        "02",
				OperationName: "reserve",
				References:    []jaegerReference{{RefType: "CHILD_OF", TraceID: testSearchTraceID, SpanID: "01"}},
				StartTime:     2010000,
				Duration:      50000,
				Tags:          []jaegerKeyValue{{Key: "error", Type: "bool", Value: true}},
				ProcessID:     "p2",
			},
		},
		Processes: map[string]jaegerProcess{
			"p1": {ServiceName: "checkout"},
			"p2": {ServiceName: "inventory"},
		},
	}
}

// TestTraceSearchFilterRequiresSameSpanToSatisfyAllConditions protects the
// combined trace search semantics on both query paths: without a trace id the
// filters are applied by Jaeger on a single span, so the local filter used for
// a trace id lookup has to require the same. Otherwise checkout would borrow
// the reserve operation and error tag of its inventory child span.
func TestTraceSearchFilterRequiresSameSpanToSatisfyAllConditions(t *testing.T) {
	fixture := traceFilterFixture()
	summary, startMicros := summarizeJaegerTrace(fixture)
	encoded, err := json.Marshal(jaegerResponse{Data: []jaegerTrace{fixture}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/traces/" + fixture.TraceID:
			_, _ = w.Write(encoded)
		case "/api/traces":
			query := r.URL.Query()
			var tags map[string]string
			if raw := query.Get("tags"); raw != "" {
				if err := json.Unmarshal([]byte(raw), &tags); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
			data := []jaegerTrace{}
			if traceMatchesSearchQuery(fixture, query.Get("service"), query.Get("operation"), tags, 0) {
				data = append(data, fixture)
			}
			body, err := json.Marshal(jaegerResponse{Data: data})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	provider := newSearchProvider(t, server.URL)

	tests := []struct {
		name    string
		service string
		op      string
		tags    map[string]string
		want    bool
	}{
		{
			name:    "service from the root cannot borrow the child operation and error tag",
			service: "checkout",
			op:      "reserve",
			tags:    map[string]string{"error": "true"},
			want:    false,
		},
		{
			name:    "service and operation of the root cannot borrow the child error tag",
			service: "checkout",
			op:      "pay",
			tags:    map[string]string{"error": "true"},
			want:    false,
		},
		{
			name:    "failing child matches its own service operation and error tag",
			service: "inventory",
			op:      "reserve",
			tags:    map[string]string{"error": "true"},
			want:    true,
		},
		{
			name:    "successful root matches its own service and operation",
			service: "checkout",
			op:      "pay",
			want:    true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			query := TraceSearchQuery{Service: test.service, Operation: test.op, Tags: test.tags}
			if got := matchesTraceSearch(summary, startMicros, fixture, query); got != test.want {
				t.Fatalf("local match = %v, want %v", got, test.want)
			}
			for _, withTraceID := range []bool{false, true} {
				searchQuery := query
				if withTraceID {
					searchQuery.TraceID = fixture.TraceID
				}
				result, err := provider.SearchTraces(context.Background(), searchQuery)
				if err != nil {
					t.Fatal(err)
				}
				got := result.Returned == 1
				if got != test.want {
					t.Fatalf("search with traceId=%v returned %d traces, want match=%v", withTraceID, result.Returned, test.want)
				}
			}
		})
	}
}

// TestTraceSearchMinDurationUsesSpanDurationOnBothPaths protects the duration
// semantics: Jaeger v1 filters minDuration on span duration, not on the trace
// wall-clock envelope, and the local trace-id path has to apply the same rule.
// Every fixture below has a trace envelope that differs from its longest span,
// and the fixture named mixed also has the long span on a different service and
// operation than the requested filters.
func TestTraceSearchMinDurationUsesSpanDurationOnBothPaths(t *testing.T) {
	const (
		divergingTraceID = "aabbccddeeff00112233445566778801"
		slowTraceID      = "aabbccddeeff00112233445566778802"
		mixedTraceID     = "aabbccddeeff00112233445566778803"
	)
	// Both spans last 40ms, but the late child stretches the trace envelope to
	// 140ms. A trace-duration filter would wrongly include it for a 100ms bound.
	diverging := jaegerTrace{
		TraceID: divergingTraceID,
		Spans: []jaegerSpan{
			{
				TraceID:       divergingTraceID,
				SpanID:        "01",
				OperationName: "pay",
				StartTime:     2000000,
				Duration:      40000,
				ProcessID:     "p1",
			},
			{
				TraceID:       divergingTraceID,
				SpanID:        "02",
				OperationName: "reserve",
				References:    []jaegerReference{{RefType: "CHILD_OF", TraceID: divergingTraceID, SpanID: "01"}},
				StartTime:     2100000,
				Duration:      40000,
				Tags:          []jaegerKeyValue{{Key: "error", Type: "bool", Value: true}},
				ProcessID:     "p2",
			},
		},
		Processes: map[string]jaegerProcess{
			"p1": {ServiceName: "checkout"},
			"p2": {ServiceName: "inventory"},
		},
	}
	// A single span reaches the 100ms threshold.
	slow := jaegerTrace{
		TraceID: slowTraceID,
		Spans: []jaegerSpan{{
			TraceID:       slowTraceID,
			SpanID:        "01",
			OperationName: "pay",
			StartTime:     2000000,
			Duration:      150000,
			ProcessID:     "p1",
		}},
		Processes: map[string]jaegerProcess{"p1": {ServiceName: "checkout"}},
	}
	// The long span belongs to inventory/reserve, while checkout/pay is short.
	// Matching duration on checkout/pay would accept a span that does not satisfy
	// the service and operation filters.
	mixed := jaegerTrace{
		TraceID: mixedTraceID,
		Spans: []jaegerSpan{
			{
				TraceID:       mixedTraceID,
				SpanID:        "01",
				OperationName: "pay",
				StartTime:     2000000,
				Duration:      40000,
				ProcessID:     "p1",
			},
			{
				TraceID:       mixedTraceID,
				SpanID:        "02",
				OperationName: "reserve",
				References:    []jaegerReference{{RefType: "CHILD_OF", TraceID: mixedTraceID, SpanID: "01"}},
				StartTime:     2010000,
				Duration:      150000,
				ProcessID:     "p2",
			},
		},
		Processes: map[string]jaegerProcess{
			"p1": {ServiceName: "checkout"},
			"p2": {ServiceName: "inventory"},
		},
	}
	candidates := []jaegerTrace{diverging, slow, mixed}
	byID := make(map[string]jaegerTrace, len(candidates))
	for _, candidate := range candidates {
		byID[candidate.TraceID] = candidate
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/traces/") {
			candidate, ok := byID[strings.TrimPrefix(r.URL.Path, "/api/traces/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			body, err := json.Marshal(jaegerResponse{Data: []jaegerTrace{candidate}})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(body)
			return
		}
		if r.URL.Path != "/api/traces" {
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		minDuration := time.Duration(0)
		if raw := query.Get("minDuration"); raw != "" {
			parsed, err := time.ParseDuration(raw)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			minDuration = parsed
		}
		var tags map[string]string
		if raw := query.Get("tags"); raw != "" {
			if err := json.Unmarshal([]byte(raw), &tags); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		data := make([]jaegerTrace, 0, len(candidates))
		for _, candidate := range candidates {
			if traceMatchesSearchQuery(candidate, query.Get("service"), query.Get("operation"), tags, minDuration) {
				data = append(data, candidate)
			}
		}
		body, err := json.Marshal(jaegerResponse{Data: data})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(body)
	}))
	defer server.Close()
	provider := newSearchProvider(t, server.URL)

	traceIDCases := []struct {
		name  string
		trace jaegerTrace
		query TraceSearchQuery
		want  bool
	}{
		{
			name:  "trace envelope over threshold is excluded when every span is shorter",
			trace: diverging,
			query: TraceSearchQuery{TraceID: divergingTraceID, Service: "checkout", Operation: "pay", MinDuration: 100 * time.Millisecond},
			want:  false,
		},
		{
			name:  "duration only with trace id uses span duration",
			trace: diverging,
			query: TraceSearchQuery{TraceID: divergingTraceID, MinDuration: 100 * time.Millisecond},
			want:  false,
		},
		{
			name:  "span over threshold matches",
			trace: slow,
			query: TraceSearchQuery{TraceID: slowTraceID, Service: "checkout", Operation: "pay", MinDuration: 100 * time.Millisecond},
			want:  true,
		},
		{
			name:  "duration has to be on the same span as service and operation",
			trace: mixed,
			query: TraceSearchQuery{TraceID: mixedTraceID, Service: "checkout", Operation: "pay", MinDuration: 100 * time.Millisecond},
			want:  false,
		},
		{
			name:  "child span satisfies all predicates",
			trace: mixed,
			query: TraceSearchQuery{TraceID: mixedTraceID, Service: "inventory", Operation: "reserve", MinDuration: 100 * time.Millisecond},
			want:  true,
		},
	}
	for _, test := range traceIDCases {
		t.Run(test.name, func(t *testing.T) {
			summary, startMicros := summarizeJaegerTrace(test.trace)
			if got := matchesTraceSearch(summary, startMicros, test.trace, test.query); got != test.want {
				t.Fatalf("local match = %v, want %v", got, test.want)
			}
			result, err := provider.SearchTraces(context.Background(), test.query)
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Returned == 1; got != test.want {
				t.Fatalf("trace id search returned %d traces, want match=%v", result.Returned, test.want)
			}
		})
	}

	backendCases := []struct {
		name        string
		service     string
		operation   string
		minDuration time.Duration
		wantIDs     []string
	}{
		{
			name:        "backend span duration filter accepts only the trace with a long matching span",
			service:     "checkout",
			operation:   "pay",
			minDuration: 100 * time.Millisecond,
			wantIDs:     []string{slowTraceID},
		},
		{
			name:        "backend duration filter matches the long child with its own service and operation",
			service:     "inventory",
			operation:   "reserve",
			minDuration: 100 * time.Millisecond,
			wantIDs:     []string{mixedTraceID},
		},
	}
	for _, test := range backendCases {
		t.Run(test.name, func(t *testing.T) {
			query := TraceSearchQuery{Service: test.service, Operation: test.operation, MinDuration: test.minDuration}
			result, err := provider.SearchTraces(context.Background(), query)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Traces) != len(test.wantIDs) {
				t.Fatalf("unexpected backend result: %#v", result.Traces)
			}
			want := make(map[string]bool, len(test.wantIDs))
			for i, id := range test.wantIDs {
				want[id] = true
				if result.Traces[i].TraceID != id {
					t.Fatalf("unexpected backend trace order: %#v", result.Traces)
				}
			}
			for _, candidate := range candidates {
				summary, startMicros := summarizeJaegerTrace(candidate)
				local := matchesTraceSearch(summary, startMicros, candidate, query)
				if local != want[candidate.TraceID] {
					t.Fatalf("local match for %s = %v, want %v", candidate.TraceID, local, want[candidate.TraceID])
				}
			}
		})
	}
}

// TestTraceSearchTimeWindowUsesMatchingSpanStartTimeOnBothPaths protects the
// time window semantics of a traceId lookup: Jaeger's memory validSpan applies
// the start/end window to the matched span's own start time, not to the trace
// earliest start time. A trace whose root starts at 2s and whose child starts
// at 4s must be excluded for the child service in the 1s-3s window and included
// in the 3s-5s window.
func TestTraceSearchTimeWindowUsesMatchingSpanStartTimeOnBothPaths(t *testing.T) {
	const traceID = "aabbccddeeff00112233445566778804"
	base := time.Unix(1700000000, 0).UTC().UnixMicro()
	fixture := jaegerTrace{
		TraceID: traceID,
		Spans: []jaegerSpan{
			{
				TraceID:       traceID,
				SpanID:        "01",
				OperationName: "pay",
				StartTime:     base + 2_000_000,
				Duration:      3_000_000,
				ProcessID:     "p1",
			},
			{
				TraceID:       traceID,
				SpanID:        "02",
				OperationName: "reserve",
				References:    []jaegerReference{{RefType: "CHILD_OF", TraceID: traceID, SpanID: "01"}},
				StartTime:     base + 4_000_000,
				Duration:      1_000_000,
				ProcessID:     "p2",
			},
		},
		Processes: map[string]jaegerProcess{
			"p1": {ServiceName: "checkout"},
			"p2": {ServiceName: "inventory"},
		},
	}
	provider := newJaegerFilterTestProvider(t, fixture)
	window := func(startSecond, endSecond int64) (time.Time, time.Time) {
		return time.UnixMicro(base + startSecond*1_000_000).UTC(), time.UnixMicro(base + endSecond*1_000_000).UTC()
	}

	tests := []struct {
		name        string
		service     string
		operation   string
		startSecond int64
		endSecond   int64
		useWindow   bool
		want        bool
	}{
		{
			name:      "trace id alone still matches",
			useWindow: false,
			want:      true,
		},
		{
			name:        "matching child span inside the later window matches",
			service:     "inventory",
			operation:   "reserve",
			startSecond: 3,
			endSecond:   5,
			useWindow:   true,
			want:        true,
		},
		{
			name:        "child span outside the earlier window does not borrow the root start",
			service:     "inventory",
			operation:   "reserve",
			startSecond: 1,
			endSecond:   3,
			useWindow:   true,
			want:        false,
		},
		{
			name:        "root span inside the earlier window matches",
			service:     "checkout",
			operation:   "pay",
			startSecond: 1,
			endSecond:   3,
			useWindow:   true,
			want:        true,
		},
		{
			name:        "trace id with window matches when a span starts inside",
			startSecond: 3,
			endSecond:   5,
			useWindow:   true,
			want:        true,
		},
		{
			name:        "trace id with window excludes the trace when no span starts inside",
			startSecond: 6,
			endSecond:   8,
			useWindow:   true,
			want:        false,
		},
		{
			name:        "window boundaries include the span start",
			service:     "inventory",
			operation:   "reserve",
			startSecond: 4,
			endSecond:   4,
			useWindow:   true,
			want:        true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			query := TraceSearchQuery{
				Service:   test.service,
				Operation: test.operation,
				TraceID:   fixture.TraceID,
			}
			if test.useWindow {
				query.StartTime, query.EndTime = window(test.startSecond, test.endSecond)
			}
			summary, startMicros := summarizeJaegerTrace(fixture)
			if got := matchesTraceSearch(summary, startMicros, fixture, query); got != test.want {
				t.Fatalf("local match = %v, want %v", got, test.want)
			}
			result, err := provider.SearchTraces(context.Background(), query)
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Returned == 1; got != test.want {
				t.Fatalf("trace id search returned %d traces, want match=%v", result.Returned, test.want)
			}
			if test.service == "" {
				return
			}
			searchQuery := query
			searchQuery.TraceID = ""
			result, err = provider.SearchTraces(context.Background(), searchQuery)
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Returned == 1; got != test.want {
				t.Fatalf("search returned %d traces, want match=%v", result.Returned, test.want)
			}
		})
	}
}

// TestTraceSearchTagsUseSpanProcessAndLogSourcesOnBothPaths protects the tag
// filter semantics of Jaeger's memory flattenTags: span tags, process tags and
// log fields of the same span all satisfy a filter, while tags of different
// spans are never combined. The window covers the whole trace so the tag check
// is what decides the outcome.
func TestTraceSearchTagsUseSpanProcessAndLogSourcesOnBothPaths(t *testing.T) {
	const traceID = "aabbccddeeff00112233445566778805"
	base := time.Unix(1700000000, 0).UTC().UnixMicro()
	fixture := jaegerTrace{
		TraceID: traceID,
		Spans: []jaegerSpan{
			{
				TraceID:       traceID,
				SpanID:        "01",
				OperationName: "pay",
				StartTime:     base,
				Duration:      1_000_000,
				Tags:          []jaegerKeyValue{{Key: "root.flag", Type: "string", Value: "yes"}},
				Logs: []jaegerLog{{
					Timestamp: base + 100_000,
					Fields:    []jaegerKeyValue{{Key: "event", Type: "string", Value: "root-timeout"}},
				}},
				ProcessID: "p1",
			},
			{
				TraceID:       traceID,
				SpanID:        "02",
				OperationName: "reserve",
				References:    []jaegerReference{{RefType: "CHILD_OF", TraceID: traceID, SpanID: "01"}},
				StartTime:     base + 200_000,
				Duration:      500_000,
				Tags:          []jaegerKeyValue{{Key: "span.flag", Type: "string", Value: "yes"}},
				Logs: []jaegerLog{{
					Timestamp: base + 300_000,
					Fields:    []jaegerKeyValue{{Key: "event", Type: "string", Value: "timeout"}},
				}},
				ProcessID: "p2",
			},
		},
		Processes: map[string]jaegerProcess{
			"p1": {
				ServiceName: "checkout",
				Tags:        []jaegerKeyValue{{Key: "service.version", Type: "string", Value: "v1"}},
			},
			"p2": {
				ServiceName: "inventory",
				Tags:        []jaegerKeyValue{{Key: "service.version", Type: "string", Value: "v2"}},
			},
		},
	}
	provider := newJaegerFilterTestProvider(t, fixture)
	start := time.UnixMicro(base - 1_000_000).UTC()
	end := time.UnixMicro(base + 1_000_000).UTC()

	tests := []struct {
		name      string
		service   string
		operation string
		tags      map[string]string
		want      bool
	}{
		{
			name:      "child process tag alone matches",
			service:   "inventory",
			operation: "reserve",
			tags:      map[string]string{"service.version": "v2"},
			want:      true,
		},
		{
			name:      "child log field alone matches",
			service:   "inventory",
			operation: "reserve",
			tags:      map[string]string{"event": "timeout"},
			want:      true,
		},
		{
			name:      "child process tag and log field on the same span match together",
			service:   "inventory",
			operation: "reserve",
			tags:      map[string]string{"service.version": "v2", "event": "timeout"},
			want:      true,
		},
		{
			name:      "child span tag process tag and log field on the same span match together",
			service:   "inventory",
			operation: "reserve",
			tags:      map[string]string{"span.flag": "yes", "service.version": "v2", "event": "timeout"},
			want:      true,
		},
		{
			name:      "root span tag process tag and log field on the same span match together",
			service:   "checkout",
			operation: "pay",
			tags:      map[string]string{"root.flag": "yes", "service.version": "v1", "event": "root-timeout"},
			want:      true,
		},
		{
			name:    "root span tag cannot be combined with child process tag",
			service: "inventory",
			tags:    map[string]string{"root.flag": "yes", "service.version": "v2"},
			want:    false,
		},
		{
			name:    "root log field cannot be combined with child process tag",
			service: "inventory",
			tags:    map[string]string{"event": "root-timeout", "service.version": "v2"},
			want:    false,
		},
		{
			name:    "child process tag cannot be borrowed by the root service span",
			service: "checkout",
			tags:    map[string]string{"service.version": "v2"},
			want:    false,
		},
		{
			name:      "child log field is not borrowed by the root service span",
			service:   "checkout",
			operation: "pay",
			tags:      map[string]string{"event": "timeout"},
			want:      false,
		},
		{
			name:      "root span tag cannot be combined with child span tag",
			service:   "checkout",
			operation: "pay",
			tags:      map[string]string{"root.flag": "yes", "span.flag": "yes"},
			want:      false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			query := TraceSearchQuery{
				Service:   test.service,
				Operation: test.operation,
				Tags:      test.tags,
				StartTime: start,
				EndTime:   end,
				TraceID:   fixture.TraceID,
			}
			summary, startMicros := summarizeJaegerTrace(fixture)
			if got := matchesTraceSearch(summary, startMicros, fixture, query); got != test.want {
				t.Fatalf("local match = %v, want %v", got, test.want)
			}
			result, err := provider.SearchTraces(context.Background(), query)
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Returned == 1; got != test.want {
				t.Fatalf("trace id search returned %d traces, want match=%v", result.Returned, test.want)
			}
			searchQuery := query
			searchQuery.TraceID = ""
			result, err = provider.SearchTraces(context.Background(), searchQuery)
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Returned == 1; got != test.want {
				t.Fatalf("search returned %d traces, want match=%v", result.Returned, test.want)
			}
		})
	}
}

// newJaegerFilterTestProvider serves candidate traces through both Jaeger
// endpoints and emulates the memory store's validSpan semantics, including the
// span time window and flattenTags.
func newJaegerFilterTestProvider(t *testing.T, candidates ...jaegerTrace) *jaegerProvider {
	t.Helper()
	byID := make(map[string]jaegerTrace, len(candidates))
	for _, candidate := range candidates {
		byID[candidate.TraceID] = candidate
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/traces/") {
			candidate, ok := byID[strings.TrimPrefix(r.URL.Path, "/api/traces/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			body, err := json.Marshal(jaegerResponse{Data: []jaegerTrace{candidate}})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(body)
			return
		}
		if r.URL.Path != "/api/traces" {
			http.NotFound(w, r)
			return
		}
		query := r.URL.Query()
		startMicros, err := parseQueryMicros(query.Get("start"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		endMicros, err := parseQueryMicros(query.Get("end"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		minDuration := time.Duration(0)
		if raw := query.Get("minDuration"); raw != "" {
			parsed, err := time.ParseDuration(raw)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			minDuration = parsed
		}
		var tags map[string]string
		if raw := query.Get("tags"); raw != "" {
			if err := json.Unmarshal([]byte(raw), &tags); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		data := make([]jaegerTrace, 0, len(candidates))
		for _, candidate := range candidates {
			if traceMatchesSearchQueryWithWindow(candidate, query.Get("service"), query.Get("operation"), tags, minDuration, startMicros, endMicros) {
				data = append(data, candidate)
			}
		}
		body, err := json.Marshal(jaegerResponse{Data: data})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return newSearchProvider(t, server.URL)
}

func parseQueryMicros(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	return strconv.ParseInt(raw, 10, 64)
}

// traceMatchesSearchQuery emulates the Jaeger query API: service, operation,
// tags and minDuration have to be satisfied by the same span. Jaeger applies
// minDuration to the span duration, not to the trace wall-clock envelope.
func traceMatchesSearchQuery(trace jaegerTrace, service, operation string, tags map[string]string, minDuration time.Duration) bool {
	return traceMatchesSearchQueryWithWindow(trace, service, operation, tags, minDuration, 0, 0)
}

// traceMatchesSearchQueryWithWindow emulates the Jaeger memory validSpan: the
// time window applies to the span start time, and the tag filter flattens span
// tags, process tags and log fields of that same span.
func traceMatchesSearchQueryWithWindow(trace jaegerTrace, service, operation string, tags map[string]string, minDuration time.Duration, startMicros, endMicros int64) bool {
	for _, span := range trace.Spans {
		if startMicros != 0 && span.StartTime < startMicros {
			continue
		}
		if endMicros != 0 && span.StartTime > endMicros {
			continue
		}
		if minDuration > 0 && time.Duration(span.Duration)*time.Microsecond < minDuration {
			continue
		}
		process := trace.Processes[span.ProcessID]
		if span.Process != nil {
			process = *span.Process
		}
		if service != "" && process.ServiceName != service {
			continue
		}
		if operation != "" && span.OperationName != operation {
			continue
		}
		spanTags := make([]jaegerKeyValue, 0, len(span.Tags)+len(process.Tags))
		spanTags = append(spanTags, span.Tags...)
		spanTags = append(spanTags, process.Tags...)
		for _, logEntry := range span.Logs {
			spanTags = append(spanTags, logEntry.Fields...)
		}
		tagsMatched := true
		for key, wanted := range tags {
			found := false
			for _, tag := range spanTags {
				if strings.EqualFold(tag.Key, key) && fmt.Sprint(tag.Value) == wanted {
					found = true
					break
				}
			}
			if !found {
				tagsMatched = false
				break
			}
		}
		if tagsMatched {
			return true
		}
	}
	return false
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
