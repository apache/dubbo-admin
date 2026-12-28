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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	observabilitycfg "github.com/apache/dubbo-admin/pkg/config/observability"
	"github.com/apache/dubbo-admin/pkg/core/logger"
)

const (
	traceQueryTimeout      = 15 * time.Second
	maxTraceResponseBytes  = int64(8 * 1024 * 1024)
	maxTraceErrorBodyBytes = int64(4096)
	maxTraceSpans          = 500
	maxTraceRoots          = 50
	maxTraceServices       = 100
	maxSpanAttributes      = 32
	maxSpanEvents          = 10
	maxEventAttributes     = 16
	maxAttributeValueBytes = 512
	tenantHeader           = "X-Scope-OrgID"
)

const (
	// relationChildOf marks a blocking dependency: the parent waited for the child.
	relationChildOf = "child_of"
	// relationFollowsFrom marks a causal link that does not make the parent wait.
	relationFollowsFrom = "follows_from"
)

type jaegerProvider struct {
	config  observabilitycfg.TraceProviderConfig
	baseURL *url.URL
	client  *http.Client
}

var jaegerTransport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	MaxIdleConns:          20,
	MaxIdleConnsPerHost:   10,
	IdleConnTimeout:       90 * time.Second,
	ResponseHeaderTimeout: traceQueryTimeout,
}

type jaegerResponse struct {
	Data   []jaegerTrace `json:"data"`
	Errors []struct {
		Code    int    `json:"code"`
		Message string `json:"msg"`
	} `json:"errors,omitempty"`
}

type jaegerTrace struct {
	TraceID   string                   `json:"traceID"`
	Spans     []jaegerSpan             `json:"spans"`
	Processes map[string]jaegerProcess `json:"processes"`
}

type jaegerSpan struct {
	TraceID       string            `json:"traceID"`
	SpanID        string            `json:"spanID"`
	OperationName string            `json:"operationName"`
	References    []jaegerReference `json:"references"`
	StartTime     int64             `json:"startTime"`
	Duration      int64             `json:"duration"`
	Tags          []jaegerKeyValue  `json:"tags"`
	Logs          []jaegerLog       `json:"logs"`
	ProcessID     string            `json:"processID"`
	Process       *jaegerProcess    `json:"process,omitempty"`
}

type jaegerReference struct {
	RefType string `json:"refType"`
	TraceID string `json:"traceID"`
	SpanID  string `json:"spanID"`
}

type jaegerProcess struct {
	ServiceName string           `json:"serviceName"`
	Tags        []jaegerKeyValue `json:"tags"`
}

type jaegerLog struct {
	Timestamp int64            `json:"timestamp"`
	Fields    []jaegerKeyValue `json:"fields"`
}

type jaegerKeyValue struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	Value any    `json:"value"`
}

func newJaegerProvider(cfg observabilitycfg.TraceProviderConfig) (*jaegerProvider, error) {
	baseURL, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid jaeger endpoint: %w", err)
	}
	if baseURL.Scheme != "http" && baseURL.Scheme != "https" {
		return nil, fmt.Errorf("invalid jaeger endpoint: scheme must be http or https")
	}
	if baseURL.Host == "" {
		return nil, fmt.Errorf("invalid jaeger endpoint: host is missing")
	}
	// A query string on the endpoint would be carried into every request URL and
	// into the transport error of a failed lookup, which reaches the tool result
	// and the model context. Credentials belong in bearerToken, so the query is
	// rejected instead of being forwarded. The error message does not repeat the
	// endpoint, because the endpoint is exactly what may hold the secret.
	if baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return nil, fmt.Errorf("invalid jaeger endpoint: query parameters are not supported, use bearerToken for credentials")
	}
	return &jaegerProvider{
		config:  cfg,
		baseURL: baseURL,
		client: &http.Client{
			Timeout:   traceQueryTimeout,
			Transport: jaegerTransport,
		},
	}, nil
}

func (p *jaegerProvider) GetTraceByID(ctx context.Context, traceID string) (*Trace, error) {
	raw, startedAt, err := p.fetchJaegerTrace(ctx, traceID)
	if err != nil {
		return nil, err
	}
	result := normalizeJaegerTrace(raw)
	logger.Sugar().Infow("trace query completed", "provider", p.config.Name, "engine", p.config.Type, "trace_id", maskedTraceID(traceID), "elapsed_ms", time.Since(startedAt).Milliseconds(), "spans", result.SpanCount, "services", result.ServiceCount, "error_spans", result.ErrorSpanCount, "truncated", result.Truncated)
	return result, nil
}

// fetchJaegerTrace reads a single trace by its identifier and returns it in the
// raw provider shape.
func (p *jaegerProvider) fetchJaegerTrace(ctx context.Context, traceID string) (jaegerTrace, time.Time, error) {
	endpoint := *p.baseURL
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/api/traces/" + traceID
	startedAt := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return jaegerTrace{}, startedAt, fmt.Errorf("failed to create jaeger request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if p.config.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+p.config.BearerToken)
	}
	if p.config.Tenant != "" {
		req.Header.Set(tenantHeader, p.config.Tenant)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		p.logFailure(traceID, startedAt, 0, "transport", err)
		// The transport error embeds the request URL, which repeats the configured
		// endpoint and carries the retrieval conditions. It is sanitized before it
		// reaches the tool result and the model context. The trace identifier is
		// kept, because the model chose it and has to be able to report which
		// lookup failed.
		return jaegerTrace{}, startedAt, fmt.Errorf("jaeger trace query failed for trace %s: %w", traceID, sanitizedTransportError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		p.logFailure(traceID, startedAt, resp.StatusCode, "not_found", nil)
		return jaegerTrace{}, startedAt, fmt.Errorf("trace %s was not found", traceID)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxTraceErrorBodyBytes))
		p.logFailure(traceID, startedAt, resp.StatusCode, "upstream_status", nil)
		return jaegerTrace{}, startedAt, fmt.Errorf("jaeger trace query failed with status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	body, err := readTraceBody(resp.Body)
	if err != nil {
		p.logFailure(traceID, startedAt, resp.StatusCode, "response_limit", err)
		if errors.Is(err, errTraceResponseTooLarge) {
			// A single trace lookup has no narrowing knob: the trace either fits
			// into the budget or it does not. State that explicitly instead of
			// returning the bare byte count.
			return jaegerTrace{}, startedAt, fmt.Errorf("%w; the trace is too large to analyze", err)
		}
		return jaegerTrace{}, startedAt, err
	}
	var upstream jaegerResponse
	if err := json.Unmarshal(body, &upstream); err != nil {
		p.logFailure(traceID, startedAt, resp.StatusCode, "decode", err)
		return jaegerTrace{}, startedAt, fmt.Errorf("failed to decode jaeger response: %w", err)
	}
	if len(upstream.Errors) > 0 {
		p.logFailure(traceID, startedAt, resp.StatusCode, "upstream_error", nil)
		return jaegerTrace{}, startedAt, fmt.Errorf("jaeger trace query failed: %s", upstream.Errors[0].Message)
	}
	if len(upstream.Data) == 0 {
		p.logFailure(traceID, startedAt, resp.StatusCode, "not_found", nil)
		return jaegerTrace{}, startedAt, fmt.Errorf("trace %s was not found", traceID)
	}
	if len(upstream.Data) != 1 || !strings.EqualFold(upstream.Data[0].TraceID, traceID) {
		p.logFailure(traceID, startedAt, resp.StatusCode, "inconsistent_response", nil)
		return jaegerTrace{}, startedAt, fmt.Errorf("jaeger returned an inconsistent response for trace %s", traceID)
	}
	return upstream.Data[0], startedAt, nil
}

// SearchTraces discovers candidate traces through the Jaeger v1 query API.
// The summaries are computed from the raw spans so that no information is lost to
// the normalization applied by the single trace lookup.
func (p *jaegerProvider) SearchTraces(ctx context.Context, query TraceSearchQuery) (*TraceSearchResult, error) {
	if query.TraceID == "" && strings.TrimSpace(query.Service) == "" {
		return nil, fmt.Errorf("service is required for trace search")
	}
	if query.TraceID != "" {
		// A trace identifier turns the query into the lookup of that one trace.
		return p.searchByTraceID(ctx, query)
	}
	values := url.Values{}
	values.Set("service", query.Service)
	if query.Operation != "" {
		values.Set("operation", query.Operation)
	}
	if len(query.Tags) > 0 {
		encoded, err := json.Marshal(query.Tags)
		if err != nil {
			return nil, fmt.Errorf("failed to encode trace search tags: %w", err)
		}
		values.Set("tags", string(encoded))
	}
	if !query.StartTime.IsZero() {
		values.Set("start", strconv.FormatInt(query.StartTime.UnixMicro(), 10))
	}
	if !query.EndTime.IsZero() {
		values.Set("end", strconv.FormatInt(query.EndTime.UnixMicro(), 10))
	}
	if query.MinDuration > 0 {
		// Jaeger parses minDuration with time.ParseDuration, so the value has to
		// carry a unit. A bare microsecond count is rejected with a 400
		// ("missing unit in duration"), so the duration is sent in its string
		// form ("250ms") instead. Jaeger v1 applies this filter to span duration,
		// not to the trace wall-clock duration.
		values.Set("minDuration", query.MinDuration.String())
	}
	if query.Limit > 0 {
		// One trace more than the caller asked for is requested. A full result
		// then proves that more traces match than were returned, which is what
		// the truncated flag has to tell the agent.
		values.Set("limit", strconv.Itoa(query.Limit+1))
	}

	endpoint := *p.baseURL
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/api/traces"
	endpoint.RawQuery = values.Encode()
	startedAt := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create jaeger search request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if p.config.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+p.config.BearerToken)
	}
	if p.config.Tenant != "" {
		req.Header.Set(tenantHeader, p.config.Tenant)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		p.logSearchFailure(query, startedAt, 0, "transport", err)
		// The transport error embeds the request URL, which repeats the configured
		// endpoint and carries the retrieval conditions. It is sanitized before it
		// reaches the tool result and the model context. The service anchor is
		// kept, because the model chose it and has to be able to report which
		// lookup failed.
		return nil, fmt.Errorf("jaeger trace search failed for service %s: %w", query.Service, sanitizedTransportError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxTraceErrorBodyBytes))
		p.logSearchFailure(query, startedAt, resp.StatusCode, "upstream_status", nil)
		return nil, fmt.Errorf("jaeger trace search failed with status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	body, err := readTraceBody(resp.Body)
	if err != nil {
		p.logSearchFailure(query, startedAt, resp.StatusCode, "response_limit", err)
		if errors.Is(err, errTraceResponseTooLarge) {
			// The whole response is parsed at once, so the search cannot degrade
			// gracefully by keeping only the traces that fit. Tell the caller how
			// to shrink the query instead: fewer traces and/or a narrower window.
			return nil, fmt.Errorf("%w; reduce the search limit or narrow the startTime/endTime window and retry", err)
		}
		return nil, err
	}
	var upstream jaegerResponse
	if err := json.Unmarshal(body, &upstream); err != nil {
		p.logSearchFailure(query, startedAt, resp.StatusCode, "decode", err)
		return nil, fmt.Errorf("failed to decode jaeger search response: %w", err)
	}
	if len(upstream.Errors) > 0 {
		p.logSearchFailure(query, startedAt, resp.StatusCode, "upstream_error", nil)
		return nil, fmt.Errorf("jaeger trace search failed: %s", upstream.Errors[0].Message)
	}
	result := summarizeJaegerTraces(upstream.Data, query.Limit)
	logger.Sugar().Infow("trace search completed", "provider", p.config.Name, "engine", p.config.Type, "service", query.Service, "elapsed_ms", time.Since(startedAt).Milliseconds(), "traces", len(result.Traces), "returned", result.Returned, "truncated", result.Truncated)
	return result, nil
}

// searchByTraceID resolves the trace the caller named and checks it against the
// remaining search conditions.
//
// The identifier is deliberately not forwarded to the Jaeger search API. As soon
// as a trace id is present the backend switches to its tracesByIDs branch, which
// fetches the trace directly and stops applying the service, operation, tag and
// duration predicates. Sending the identifier together with the filters would
// therefore answer a different question than the caller asked, for example
// returning a healthy trace for a search that asked for a failed one.
//
// The conditions are applied here instead, so the combined semantics of the tool
// arguments hold: the identifier selects the trace and the filters decide
// whether it is part of the result.
func (p *jaegerProvider) searchByTraceID(ctx context.Context, query TraceSearchQuery) (*TraceSearchResult, error) {
	raw, startedAt, err := p.fetchJaegerTrace(ctx, query.TraceID)
	if err != nil {
		return nil, err
	}
	summary, startMicros := summarizeJaegerTrace(raw)
	result := &TraceSearchResult{Traces: []TraceSummary{}, SourceEngine: "jaeger"}
	if matchesTraceSearch(summary, startMicros, raw, query) {
		result.Traces = append(result.Traces, summary)
		result.Returned = len(result.Traces)
	}
	logger.Sugar().Infow("trace search completed", "provider", p.config.Name, "engine", p.config.Type, "service", query.Service, "trace_id", maskedTraceID(query.TraceID), "elapsed_ms", time.Since(startedAt).Milliseconds(), "traces", len(result.Traces), "returned", result.Returned, "truncated", result.Truncated)
	return result, nil
}

// matchesTraceSearch applies the search conditions to a trace that was resolved
// by its identifier.
//
// The semantics follow the Jaeger v1 query API: service, operation, tags,
// minDuration and the start/end window are span predicates and have to be
// satisfied by the same span. Jaeger's memory validSpan applies minDuration to
// the span duration and the time window to the span's own start time, not to
// the trace wall-clock envelope or the earliest span of the trace. Checking the
// trace envelope here would accept a trace whose envelope meets the threshold
// while every retained span is shorter, and a cross-boundary trace would match
// or miss based on a different span than the one selected by the filters.
// Matching service, operation and tags on different spans would similarly let a
// checkout trace match a reserve operation with an error tag when only its
// inventory child ran reserve and failed.
func matchesTraceSearch(_ TraceSummary, _ int64, raw jaegerTrace, query TraceSearchQuery) bool {
	hasSpanPredicates := query.Service != "" || query.Operation != "" || len(query.Tags) > 0 || query.MinDuration > 0
	hasTimeWindow := !query.StartTime.IsZero() || !query.EndTime.IsZero()
	if !hasSpanPredicates && !hasTimeWindow {
		return true
	}
	var startMicros, endMicros int64
	if !query.StartTime.IsZero() {
		startMicros = query.StartTime.UnixMicro()
	}
	if !query.EndTime.IsZero() {
		endMicros = query.EndTime.UnixMicro()
	}
	for _, rawSpan := range raw.Spans {
		// Jaeger's memory validSpan applies the time window to the span's own
		// start time. Comparing it against the earliest start of the trace would
		// drop a matching span that starts inside the window while the trace
		// started before it, and accept a matching span that starts after the
		// window because an earlier span of the trace started inside it.
		if !query.StartTime.IsZero() && rawSpan.StartTime < startMicros {
			continue
		}
		if !query.EndTime.IsZero() && rawSpan.StartTime > endMicros {
			continue
		}
		if query.MinDuration > 0 && time.Duration(rawSpan.Duration)*time.Microsecond < query.MinDuration {
			continue
		}
		process := raw.Processes[rawSpan.ProcessID]
		if rawSpan.Process != nil {
			process = *rawSpan.Process
		}
		if query.Service != "" && process.ServiceName != query.Service {
			continue
		}
		if query.Operation != "" && rawSpan.OperationName != query.Operation {
			continue
		}
		if len(query.Tags) > 0 && !spanHasTags(jaegerSpanTags(rawSpan, process), query.Tags) {
			continue
		}
		return true
	}
	return false
}

// jaegerSpanTags flattens the tag sources of one span the way Jaeger's memory
// store does in flattenTags: span tags, process tags and log fields all take
// part in the tag filter. The sources are only merged inside the same span;
// tags of another span in the trace are never borrowed.
func jaegerSpanTags(rawSpan jaegerSpan, process jaegerProcess) []jaegerKeyValue {
	total := len(rawSpan.Tags) + len(process.Tags)
	for _, logEntry := range rawSpan.Logs {
		total += len(logEntry.Fields)
	}
	tags := make([]jaegerKeyValue, 0, total)
	tags = append(tags, rawSpan.Tags...)
	tags = append(tags, process.Tags...)
	for _, logEntry := range rawSpan.Logs {
		tags = append(tags, logEntry.Fields...)
	}
	return tags
}

// spanHasTags reports whether the span carries all of the requested tags.
func spanHasTags(tags []jaegerKeyValue, wanted map[string]string) bool {
	for key, value := range wanted {
		found := false
		for _, tag := range tags {
			if strings.EqualFold(tag.Key, key) && attributeValueMatches(tag.Value, value) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// attributeValueMatches reports whether the provider tag value equals the
// requested filter value.
//
// JSON numbers decode into float64, and the human readable formatter renders
// large floats with scientific notation: 1500000 becomes "1.5e+06" instead of
// "1500000". A plain string comparison would then never match a decimal filter,
// so after the direct comparison a numeric tag is compared against a numeric
// filter as a number as well.
func attributeValueMatches(tagValue any, wanted string) bool {
	if formatAttributeValue(tagValue) == wanted {
		return true
	}
	tagNumber, ok := numericAttributeValue(tagValue)
	if !ok {
		return false
	}
	wantedNumber, err := strconv.ParseFloat(strings.TrimSpace(wanted), 64)
	if err != nil {
		return false
	}
	return tagNumber == wantedNumber
}

// numericAttributeValue extracts the numeric value of a provider tag, when the
// tag itself carries a number.
func numericAttributeValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	}
	return 0, false
}

// jaegerTraceSummary keeps the numeric start time next to the summary so the result
// can be ordered on the absolute timeline instead of on the formatted timestamp.
type jaegerTraceSummary struct {
	summary     TraceSummary
	startMicros int64
}

// summarizeJaegerTraces converts the raw traces into bounded per-trace summaries.
func summarizeJaegerTraces(traces []jaegerTrace, limit int) *TraceSearchResult {
	result := &TraceSearchResult{Traces: []TraceSummary{}, SourceEngine: "jaeger"}
	summaries := make([]jaegerTraceSummary, 0, len(traces))
	for _, trace := range traces {
		summary, startMicros := summarizeJaegerTrace(trace)
		summaries = append(summaries, jaegerTraceSummary{summary: summary, startMicros: startMicros})
	}
	// The provider was asked for one trace more than the caller wants, so a
	// result that reached that limit proves that more traces match than were
	// returned. Without the extra trace a full result would look complete.
	if limit > 0 && len(summaries) > limit {
		result.Truncated = true
		summaries = newestJaegerTraceSummaries(summaries, limit)
	}
	if len(summaries) > maxSearchTraceSummaries {
		summaries = newestJaegerTraceSummaries(summaries, maxSearchTraceSummaries)
		result.Truncated = true
	}
	// The display order is ascending, so the oldest trace is listed first.
	sort.SliceStable(summaries, func(i, j int) bool {
		if summaries[i].startMicros != summaries[j].startMicros {
			return summaries[i].startMicros < summaries[j].startMicros
		}
		return summaries[i].summary.TraceID < summaries[j].summary.TraceID
	})
	for _, item := range summaries {
		result.Traces = append(result.Traces, item.summary)
	}
	result.Returned = len(result.Traces)
	return result
}

// newestJaegerTraceSummaries keeps the summaries with the most recent start
// times.
//
// The selection has to happen before the ascending display order is applied.
// Jaeger's own memory backend retains the newest entries when it applies a
// limit, and an investigation of the most recent request must not lose it to an
// older one.
func newestJaegerTraceSummaries(summaries []jaegerTraceSummary, limit int) []jaegerTraceSummary {
	if limit <= 0 || len(summaries) <= limit {
		return summaries
	}
	ordered := make([]jaegerTraceSummary, len(summaries))
	copy(ordered, summaries)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].startMicros != ordered[j].startMicros {
			return ordered[i].startMicros > ordered[j].startMicros
		}
		return ordered[i].summary.TraceID > ordered[j].summary.TraceID
	})
	return ordered[:limit]
}

// summarizeJaegerTrace derives the summary of one trace from all of its raw spans.
func summarizeJaegerTrace(input jaegerTrace) (TraceSummary, int64) {
	summary := TraceSummary{TraceID: input.TraceID}
	services := map[string]struct{}{}
	var minStart, maxEnd int64
	hasStart := false
	var rootSpan jaegerSpan
	hasRoot := false
	genai := false
	// The span ids of the trace decide which spans are roots: a span whose parent
	// is not part of the trace is an orphan and roots the trace on its own.
	spanIDs := make(map[string]struct{}, len(input.Spans))
	for _, rawSpan := range input.Spans {
		if rawSpan.SpanID != "" {
			spanIDs[rawSpan.SpanID] = struct{}{}
		}
	}
	for _, rawSpan := range input.Spans {
		process := input.Processes[rawSpan.ProcessID]
		if rawSpan.Process != nil {
			process = *rawSpan.Process
		}
		if process.ServiceName != "" {
			services[process.ServiceName] = struct{}{}
		}
		if errorSpan, _ := spanStatus(rawSpan.Tags); errorSpan {
			summary.ErrorSpanCount++
		}
		if hasGenAIJaegerTags(rawSpan.Tags) {
			genai = true
		}
		if !hasStart || rawSpan.StartTime < minStart {
			minStart = rawSpan.StartTime
			hasStart = true
		}
		if end := rawSpan.StartTime + rawSpan.Duration; end > maxEnd {
			maxEnd = end
		}
		if isJaegerRootSpan(rawSpan, spanIDs) && (!hasRoot || betterJaegerRoot(rawSpan, rootSpan)) {
			rootSpan = rawSpan
			hasRoot = true
			summary.RootService = process.ServiceName
			summary.RootOperation = rawSpan.OperationName
		}
	}
	summary.SpanCount = len(input.Spans)
	summary.ServiceCount = len(services)
	summary.HasError = summary.ErrorSpanCount > 0
	if hasStart {
		summary.StartTime = jaegerMicrosTime(minStart)
		summary.DurationMicros = maxEnd - minStart
	}
	if genai {
		summary.TraceKind = "genai"
	}
	return summary, minStart
}

// isRootSpan reports whether a span roots the trace. A span roots the trace when
// it has no parent reference at all, or when the referenced parent is not part
// of the retained span list. The latter are orphans whose parent was dropped by
// the sampling or by the span limit; they are the topmost spans still visible,
// so they have to root the trace on their own. The search summary, the detail
// lookup and the analyzer share this rule, otherwise the same trace would be
// reported with different roots by the three tools.
func isRootSpan(parentID string, parentPresent bool) bool {
	return parentID == "" || !parentPresent
}

// isJaegerRootSpan reports whether the raw provider span roots the trace.
func isJaegerRootSpan(rawSpan jaegerSpan, spanIDs map[string]struct{}) bool {
	parentID, _ := parentLink(rawSpan.References)
	_, present := spanIDs[parentID]
	return isRootSpan(parentID, present)
}

// betterJaegerRoot prefers the root span that finishes last, because that span
// determines the end of the request.
func betterJaegerRoot(candidate, current jaegerSpan) bool {
	candidateEnd := candidate.StartTime + candidate.Duration
	currentEnd := current.StartTime + current.Duration
	if candidateEnd != currentEnd {
		return candidateEnd > currentEnd
	}
	if candidate.Duration != current.Duration {
		return candidate.Duration > current.Duration
	}
	return candidate.SpanID < current.SpanID
}

// hasGenAIJaegerTags detects generative AI attributes on raw provider tags without
// allocating a normalized attribute map.
func hasGenAIJaegerTags(tags []jaegerKeyValue) bool {
	for _, tag := range tags {
		if isGenAIAttributeKey(tag.Key) {
			return true
		}
	}
	return false
}

// hasNonContentGenAIJaegerTags reports whether raw provider tags carried a
// non-content gen_ai.* attribute. Before the whitelist filter, unknown keys were
// kept in normalized attributes and marked the span as generative AI, while the
// Opt-In content keys were already dropped. Tracking that fact separately keeps the
// analyzer classification stable after unrecognized values are omitted.
func hasNonContentGenAIJaegerTags(tags []jaegerKeyValue) bool {
	for _, tag := range tags {
		if isGenAIAttributeKey(tag.Key) && !isGenAIContentAttributeKey(tag.Key) {
			return true
		}
	}
	return false
}

func normalizeJaegerTrace(input jaegerTrace) *Trace {
	result := &Trace{TraceID: input.TraceID, SourceEngine: "jaeger", SpanCount: len(input.Spans), Spans: []Span{}}
	serviceSet := map[string]struct{}{}
	var minStart, maxEnd int64
	spans := input.Spans
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].StartTime < spans[j].StartTime })
	spanIDs := make(map[string]struct{}, len(spans))
	for _, rawSpan := range spans {
		if rawSpan.SpanID != "" {
			spanIDs[rawSpan.SpanID] = struct{}{}
		}
	}
	for _, rawSpan := range spans {
		process := input.Processes[rawSpan.ProcessID]
		if rawSpan.Process != nil {
			process = *rawSpan.Process
		}
		if process.ServiceName != "" {
			serviceSet[process.ServiceName] = struct{}{}
		}
		if errorSpan, _ := spanStatus(rawSpan.Tags); errorSpan {
			result.ErrorSpanCount++
		}
		parentID, _ := parentLink(rawSpan.References)
		_, parentPresent := spanIDs[parentID]
		if isRootSpan(parentID, parentPresent) {
			if len(result.RootSpanIDs) < maxTraceRoots {
				result.RootSpanIDs = append(result.RootSpanIDs, rawSpan.SpanID)
			} else {
				result.Truncated = true
			}
		}
		end := rawSpan.StartTime + rawSpan.Duration
		if minStart == 0 || rawSpan.StartTime < minStart {
			minStart = rawSpan.StartTime
		}
		if end > maxEnd {
			maxEnd = end
		}
	}
	if len(spans) > maxTraceSpans {
		spans = spans[:maxTraceSpans]
		result.Truncated = true
		// A clipped span can be the parent of a retained one, so the tree the
		// analyzer builds is incomplete. The retained spans stay candidates, but
		// no failure can be named as the root cause.
		result.SpansTruncated = true
	}
	for _, rawSpan := range spans {
		process := input.Processes[rawSpan.ProcessID]
		if rawSpan.Process != nil {
			process = *rawSpan.Process
		}
		span := normalizeJaegerSpan(rawSpan, process)
		result.Spans = append(result.Spans, span)
		if span.Truncated {
			result.Truncated = true
		}
	}
	result.ReturnedSpanCount = len(result.Spans)
	for service := range serviceSet {
		result.Services = append(result.Services, service)
	}
	sort.Strings(result.Services)
	result.ServiceCount = len(result.Services)
	if len(result.Services) > maxTraceServices {
		result.Services = result.Services[:maxTraceServices]
		result.Truncated = true
	}
	if minStart > 0 {
		result.StartTime = jaegerMicrosTime(minStart)
		result.DurationMicros = maxEnd - minStart
	}
	return result
}

func normalizeJaegerSpan(input jaegerSpan, process jaegerProcess) Span {
	attributes, attributesTruncated := normalizeKeyValues(input.Tags, maxSpanAttributes)
	for _, processTag := range process.Tags {
		if isDroppedGenAIAttributeKey(processTag.Key) {
			// A resource tag can repeat a span attribute name. Apply the same
			// whitelist policy before the "process." prefix hides the original key.
			continue
		}
		key := "process." + processTag.Key
		if _, exists := attributes[key]; exists {
			continue
		}
		if len(attributes) >= maxSpanAttributes {
			attributesTruncated = true
			break
		}
		value := formatAttributeValue(processTag.Value)
		if truncatedValue, truncated := truncateUTF8(value, maxAttributeValueBytes); truncated {
			value = truncatedValue
			attributesTruncated = true
		}
		attributes[key] = value
	}
	parentID, relation := parentLink(input.References)
	span := Span{
		SpanID:         input.SpanID,
		ParentSpanID:   parentID,
		ParentRelation: relation,
		ServiceName:    process.ServiceName,
		OperationName:  input.OperationName,
		StartTime:      jaegerMicrosTime(input.StartTime),
		DurationMicros: input.Duration,
		Status:         "UNSET",
		Attributes:     attributes,
		Truncated:      attributesTruncated,
		genAIMarked:    hasNonContentGenAIJaegerTags(input.Tags),
	}
	span.Error, span.Status = spanStatus(input.Tags)
	for i, logEntry := range input.Logs {
		if i >= maxSpanEvents {
			span.Truncated = true
			break
		}
		eventAttributes, truncated := normalizeKeyValues(logEntry.Fields, maxEventAttributes)
		span.Events = append(span.Events, Event{Timestamp: jaegerMicrosTime(logEntry.Timestamp), Attributes: eventAttributes})
		span.Truncated = span.Truncated || truncated
	}
	return span
}

// normalizeKeyValues converts the provider tags into an attribute map.
//
// Non-gen_ai attributes keep their existing behavior. GenAI attributes are handled as
// a whitelist: only recognized non-content keys are retained (and prioritized); Opt-In
// content, legacy prompt/completion keys and unknown gen_ai.* keys are dropped before
// the budget is applied. Their values may embed prompts, completions, tool definitions
// or other PII, which must never reach a tool result, and dropping them frees the
// budget for the attributes the diagnosis actually reads.
//
// The diagnostic attributes are added first, so they survive the limit even when
// the provider reported many more tags. Dropping one of them would silently
// change the diagnosis: the analyzer reads the error classification, the failure
// status and the generative AI conventions from exactly these attributes.
func normalizeKeyValues(values []jaegerKeyValue, limit int) (map[string]string, bool) {
	result := make(map[string]string, min(limit, len(values)))
	truncated := false
	add := func(item jaegerKeyValue) {
		if _, exists := result[item.Key]; exists {
			return
		}
		if len(result) >= limit {
			truncated = true
			return
		}
		value := formatAttributeValue(item.Value)
		if truncatedValue, valueTruncated := truncateUTF8(value, maxAttributeValueBytes); valueTruncated {
			value = truncatedValue
			truncated = true
		}
		result[item.Key] = value
	}
	for _, item := range values {
		if isDroppedGenAIAttributeKey(item.Key) {
			continue
		}
		if isDiagnosticAttribute(item.Key) {
			add(item)
		}
	}
	for _, item := range values {
		if isDroppedGenAIAttributeKey(item.Key) {
			continue
		}
		if !isDiagnosticAttribute(item.Key) {
			add(item)
		}
	}
	return result, truncated
}

// isDiagnosticAttribute reports whether an attribute carries a fact the diagnosis
// is derived from: the failure status, the error classification or a recognized,
// non-content generative AI convention attribute. Unknown and legacy gen_ai.* keys
// are not diagnostic; normalization drops them before this check is reached.
func isDiagnosticAttribute(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	switch normalized {
	case "error", "otel.status_code", "status.code",
		errorTypeAttribute, errorMessageAttribute,
		exceptionTypeAttribute, exceptionMessageAttribute,
		spanEventNameAttribute:
		return true
	}
	return isRetainedGenAIAttributeKey(normalized)
}

func spanStatus(tags []jaegerKeyValue) (bool, string) {
	status := "UNSET"
	errorSpan := false
	for _, tag := range tags {
		key := strings.ToLower(tag.Key)
		value := strings.ToLower(formatAttributeValue(tag.Value))
		switch key {
		case "error":
			if value == "true" || value == "1" {
				errorSpan = true
				status = "ERROR"
			}
		case "otel.status_code", "status.code":
			if value == "error" {
				errorSpan = true
				status = "ERROR"
			} else if value == "ok" && !errorSpan {
				status = "OK"
			}
		}
	}
	return errorSpan, status
}

// parentLink resolves the parent of a span together with the relation type that
// established the link.
//
// The relation type decides whether the child blocks the parent: a CHILD_OF
// dependency makes the parent wait for the child, a FOLLOWS_FROM link only
// records a causal relationship. Without the type a background task would be
// counted as blocking time of the request that triggered it.
func parentLink(references []jaegerReference) (string, string) {
	for _, reference := range references {
		if strings.EqualFold(reference.RefType, "CHILD_OF") {
			return reference.SpanID, relationChildOf
		}
	}
	for _, reference := range references {
		if strings.EqualFold(reference.RefType, "FOLLOWS_FROM") {
			return reference.SpanID, relationFollowsFrom
		}
	}
	if len(references) > 0 {
		// An unknown relation type keeps the conservative reading: the child is
		// treated as a blocking dependency.
		return references[0].SpanID, relationChildOf
	}
	return "", ""
}

func formatAttributeValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64)
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprint(typed)
		}
		return string(encoded)
	}
}

func jaegerMicrosTime(value int64) string {
	return time.Unix(0, value*int64(time.Microsecond)).UTC().Format(time.RFC3339Nano)
}

// errTraceResponseTooLarge marks a provider response that did not fit into the
// response budget. The callers wrap it with the remediation that applies to their
// query, because a search can be narrowed with limit and a time window while a
// single trace lookup cannot.
var errTraceResponseTooLarge = errors.New("jaeger response exceeds the response size limit")

func readTraceBody(reader io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, maxTraceResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read jaeger response: %w", err)
	}
	if int64(len(body)) > maxTraceResponseBytes {
		return nil, fmt.Errorf("%w (%d bytes)", errTraceResponseTooLarge, maxTraceResponseBytes)
	}
	return body, nil
}

func maskedTraceID(traceID string) string {
	if len(traceID) <= 8 {
		return traceID
	}
	return "..." + traceID[len(traceID)-8:]
}

func truncateUTF8(value string, limit int) (string, bool) {
	if len(value) <= limit {
		return value, false
	}
	value = value[:limit]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value, true
}

// logFailure records a failed trace query. The error is sanitized, because the
// design document section 10 only allows the provider name, the service name, the
// elapsed time, the error type and the upstream status code in a failure log: the
// query payload must never be logged.
func (p *jaegerProvider) logFailure(traceID string, startedAt time.Time, status int, errorType string, err error) {
	fields := []any{"provider", p.config.Name, "engine", p.config.Type, "trace_id", maskedTraceID(traceID), "elapsed_ms", time.Since(startedAt).Milliseconds(), "error_type", errorType}
	if status != 0 {
		fields = append(fields, "upstream_status", status)
	}
	if sanitized := sanitizeTransportError(err); sanitized != nil {
		fields = append(fields, "error", sanitized)
	}
	logger.Sugar().Warnw("trace query failed", fields...)
}

// logSearchFailure records a failed search. The query payload and the credentials
// are deliberately left out so the log never leaks the lookup filters. The service
// name is kept because it is the only anchor of the failed lookup, but the error
// is sanitized because it would otherwise repeat the whole request URL.
func (p *jaegerProvider) logSearchFailure(query TraceSearchQuery, startedAt time.Time, status int, errorType string, err error) {
	fields := []any{"provider", p.config.Name, "engine", p.config.Type, "service", query.Service, "elapsed_ms", time.Since(startedAt).Milliseconds(), "error_type", errorType}
	if query.TraceID != "" {
		fields = append(fields, "trace_id", maskedTraceID(query.TraceID))
	}
	if status != 0 {
		fields = append(fields, "upstream_status", status)
	}
	if sanitized := sanitizeTransportError(err); sanitized != nil {
		fields = append(fields, "error", sanitized)
	}
	logger.Sugar().Warnw("trace search failed", fields...)
}

// TODO: the tool result still returns the upstream error text of a failed
// response unchanged, and that text can carry sensitive data of the returned
// spans, such as user identifiers or business data. The request URL is no
// longer part of it, because the transport error is sanitized. A production
// deployment still has to decide per deployment scenario whether the span
// content of the tool result is filtered or redacted. That mechanism is not
// implemented yet, this round only records the decision.

// sanitizeTransportError removes the request URL from a transport failure.
// http.Client.Do reports transport problems as *url.Error, whose message embeds
// the full request URL including the query string. The query carries the caller's
// filters and may contain business identifiers or secrets, so only the inner
// error is kept: it still explains the failure ("dial tcp ...: connection refused")
// without repeating the payload. The function guards the failure logs and the
// tool result.
func sanitizeTransportError(err error) error {
	if err == nil {
		return nil
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Err == nil {
			return nil
		}
		return urlErr.Err
	}
	return err
}

// sanitizedTransportError returns the sanitized form of a transport failure and
// never returns nil. The tool result needs a message in every case, while the
// failure logs only add the field when there is something to report.
func sanitizedTransportError(err error) error {
	if sanitized := sanitizeTransportError(err); sanitized != nil {
		return sanitized
	}
	return errors.New("unknown transport error")
}
