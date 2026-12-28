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

package sse

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"dubbo-admin-ai/schema"

	"github.com/firebase/genkit/go/ai"
	"github.com/gin-gonic/gin"
)

func TestSSEHandlerTextStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/stream", func(c *gin.Context) {
		writer, err := NewStreamWriter(c)
		if err != nil {
			t.Errorf("NewStreamWriter() error = %v", err)
			return
		}
		handler := NewStreamHandler(writer, "session")
		if err := handler.HandleText("hello", 0); err != nil {
			t.Errorf("HandleText() error = %v", err)
		}
		if err := handler.HandleContentBlockStop(0); err != nil {
			t.Errorf("HandleContentBlockStop() error = %v", err)
		}
		if err := handler.FinishStream(); err != nil {
			t.Errorf("FinishStream() error = %v", err)
		}
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "/stream", nil)
	router.ServeHTTP(recorder, request)

	body := recorder.Body.String()
	for _, event := range []string{"message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_stop"} {
		if !strings.Contains(body, "event: "+event) {
			t.Fatalf("SSE body = %q, missing event %q", body, event)
		}
	}
	if recorder.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", recorder.Header().Get("Content-Type"))
	}
}

func TestStreamWriterRejectsCanceledContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	router := gin.New()
	router.GET("/stream", func(c *gin.Context) {
		c.Request = c.Request.WithContext(ctx)
		writer, err := NewStreamWriter(c)
		if err != nil {
			t.Errorf("NewStreamWriter() error = %v", err)
			return
		}
		if err := writer.WriteMessageStop(); err == nil {
			t.Error("WriteMessageStop() succeeded, want context cancellation error")
		}
	})
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/stream", nil))
}

func TestMessageDeltaForwardsFinalObservation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	observation := &schema.Observation{
		Degraded:          true,
		DegradationReason: schema.DegradationReasonPersistenceUnavailable,
		UsageInfo:         &ai.GenerationUsage{InputTokens: 3, OutputTokens: 5, TotalTokens: 8},
	}
	for _, tc := range []struct {
		name   string
		output schema.Schema
	}{
		{name: "pointer", output: observation},
		{name: "value", output: *observation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.GET("/stream", func(c *gin.Context) {
				writer, err := NewStreamWriter(c)
				if err != nil {
					t.Errorf("NewStreamWriter() error = %v", err)
					return
				}
				handler := NewStreamHandler(writer, "session")
				if err := handler.HandleText("answer only once", 0); err != nil {
					t.Errorf("HandleText() error = %v", err)
				}
				if err := handler.MessageDeltaWithUsage("end_turn", tc.output); err != nil {
					t.Errorf("MessageDeltaWithUsage() error = %v", err)
				}
				if err := handler.FinishStream(); err != nil {
					t.Errorf("FinishStream() error = %v", err)
				}
			})
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest("GET", "/stream", nil))
			body := recorder.Body.String()
			if strings.Count(body, "answer only once") != 1 {
				t.Fatalf("SSE body = %q, want the answer exactly once", body)
			}
			prefix := "event: message_delta\ndata: "
			start := strings.Index(body, prefix)
			if start < 0 {
				t.Fatalf("SSE body = %q, missing message_delta", body)
			}
			start += len(prefix)
			end := strings.Index(body[start:], "\n\n")
			if end < 0 {
				t.Fatalf("SSE body = %q, unterminated message_delta", body)
			}
			var payload struct {
				Type  SSEType             `json:"type"`
				Delta *Delta              `json:"delta"`
				Usage *ai.GenerationUsage `json:"usage"`
				Final *schema.Observation `json:"final"`
			}
			if err := json.Unmarshal([]byte(body[start:start+end]), &payload); err != nil {
				t.Fatalf("message_delta payload = %q, error = %v", body[start:start+end], err)
			}
			if payload.Type != MessageDelta || payload.Delta == nil || payload.Delta.StopReason == nil || *payload.Delta.StopReason != "end_turn" {
				t.Fatalf("message_delta payload = %+v, want end_turn stop reason", payload)
			}
			if payload.Usage == nil || payload.Usage.InputTokens != 3 || payload.Usage.OutputTokens != 5 || payload.Usage.TotalTokens != 8 {
				t.Fatalf("message_delta usage = %+v, want 3/5/8", payload.Usage)
			}
			if payload.Final == nil || !payload.Final.Degraded || payload.Final.DegradationReason != schema.DegradationReasonPersistenceUnavailable {
				t.Fatalf("message_delta final = %+v, want PERSISTENCE_UNAVAILABLE degradation", payload.Final)
			}
			if strings.Index(body, "event: message_delta") > strings.Index(body, "event: message_stop") {
				t.Fatalf("SSE body = %q, want message_delta before message_stop", body)
			}
		})
	}
}
