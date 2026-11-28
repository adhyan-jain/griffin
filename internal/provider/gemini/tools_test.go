package gemini

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestChatWithToolsParsesFunctionCallAndSendsDeclarations(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		if r.Header.Get("x-goog-api-key") != "k" {
			t.Error("key header missing")
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"list_tasks","args":{"limit":3}},"thoughtSignature":"sig"}]}}]}`))
	}))
	defer srv.Close()
	c := &Client{APIKey: "k", Model: "m", BaseURL: srv.URL}
	rep, err := c.ChatWithTools(context.Background(), "sys", []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
		[]FunctionDecl{{Name: "list_tasks", Description: "d", Parameters: map[string]any{"type": "object"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Calls) != 1 || rep.Calls[0].Name != "list_tasks" || rep.Calls[0].Args["limit"].(float64) != 3 {
		t.Fatalf("calls = %+v", rep.Calls)
	}
	if rep.Raw.Parts[0].ThoughtSignature != "sig" {
		t.Fatal("thought signature must be kept for the next turn")
	}
	tools := got["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)
	if tools[0].(map[string]any)["name"] != "list_tasks" {
		t.Fatalf("tools = %v", got["tools"])
	}
}

func TestChatWithToolsSendsFunctionResponseAndReadsText(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"All set."}]}}]}`))
	}))
	defer srv.Close()
	c := &Client{APIKey: "k", BaseURL: srv.URL}
	rep, err := c.ChatWithTools(context.Background(), "sys", []Content{
		{Role: "user", Parts: []Part{{Text: "hi"}}},
		{Role: "model", Parts: []Part{{FunctionCall: &FunctionCall{Name: "x"}}}},
		{Role: "user", Parts: []Part{{FunctionResponse: &FunctionResponse{Name: "x", Response: map[string]any{"result": "ok"}}}}},
	}, nil)
	if err != nil || rep.Text != "All set." || len(rep.Calls) != 0 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if !strings.Contains(body, `"functionResponse"`) || strings.Contains(body, `"tools"`) {
		t.Fatalf("body = %s", body)
	}
}

func TestChatWithToolsFallsBackOnceWhenModelOverloaded(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if strings.Contains(r.URL.Path, "main") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"gone"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"hi"}]}}]}`))
	}))
	defer srv.Close()
	c := &Client{APIKey: "k", Model: "main", Fallback: "alt", BaseURL: srv.URL}
	rep, err := c.ChatWithTools(context.Background(), "s", []Content{{Role: "user", Parts: []Part{{Text: "x"}}}}, nil)
	if err != nil || rep.Text != "hi" {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
}

func TestChatWithToolsNotConfigured(t *testing.T) {
	_, err := (&Client{}).ChatWithTools(context.Background(), "s", []Content{{Role: "user"}}, nil)
	if err != ErrNotConfigured {
		t.Fatalf("err = %v", err)
	}
}

func TestChatWithTools_QuotaExhaustionAndFallbackChain(t *testing.T) {
	ResetExhaustionCache()
	defer ResetExhaustionCache()

	var mainHits, altHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "flash-main") {
			atomic.AddInt32(&mainHits, 1)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{
				"error": {
					"code": 429,
					"message": "Resource has been exhausted (check quota).",
					"status": "RESOURCE_EXHAUSTED",
					"details": [{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"30s"}]
				}
			}`))
			return
		}
		if strings.Contains(r.URL.Path, "lite-fallback") {
			atomic.AddInt32(&altHits, 1)
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"fallback answer"}]}}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := &Client{
		APIKey:   "test-key",
		Model:    "flash-main",
		Fallback: "lite-fallback",
		BaseURL:  srv.URL,
	}

	// 1. First call: flash-main fails with 429 (1 hit), falls back to lite-fallback (1 hit)
	rep, err := c.ChatWithTools(context.Background(), "sys", []Content{{Role: "user", Parts: []Part{{Text: "hello"}}}}, nil)
	if err != nil || rep.Text != "fallback answer" {
		t.Fatalf("unexpected reply: %+v, err: %v", rep, err)
	}
	if atomic.LoadInt32(&mainHits) != 1 || atomic.LoadInt32(&altHits) != 1 {
		t.Fatalf("expected mainHits=1, altHits=1, got mainHits=%d, altHits=%d", mainHits, altHits)
	}

	// 2. Second call: flash-main is cached as exhausted, so it should NOT be called at all! Only alt is called (2 hits total)
	rep2, err := c.ChatWithTools(context.Background(), "sys", []Content{{Role: "user", Parts: []Part{{Text: "hello again"}}}}, nil)
	if err != nil || rep2.Text != "fallback answer" {
		t.Fatalf("unexpected second reply: %+v, err: %v", rep2, err)
	}
	if atomic.LoadInt32(&mainHits) != 1 {
		t.Fatalf("expected cached mainHits=1 (no second call), got %d", mainHits)
	}
	if atomic.LoadInt32(&altHits) != 2 {
		t.Fatalf("expected altHits=2, got %d", altHits)
	}
}

func TestChatWithTools_AllModelsExhaustedReturnsResetTime(t *testing.T) {
	ResetExhaustionCache()
	defer ResetExhaustionCache()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{
			"error": {
				"code": 429,
				"message": "Resource has been exhausted.",
				"status": "RESOURCE_EXHAUSTED",
				"details": [{"retryDelay":"45s"}]
			}
		}`))
	}))
	defer srv.Close()

	c := &Client{
		APIKey:   "test-key",
		Model:    "flash-main",
		Fallback: "lite-fallback",
		BaseURL:  srv.URL,
	}

	_, err := c.ChatWithTools(context.Background(), "sys", []Content{{Role: "user", Parts: []Part{{Text: "test"}}}}, nil)
	if err == nil {
		t.Fatal("expected error when both models are exhausted")
	}

	qe, ok := AsQuotaExhausted(err)
	if !ok || qe == nil {
		t.Fatalf("expected QuotaExhaustedError, got %v", err)
	}
	if qe.RetryDelay <= 0 {
		t.Fatalf("expected positive RetryDelay, got %v", qe.RetryDelay)
	}
	if qe.ResetTime.IsZero() {
		t.Fatal("expected non-zero ResetTime")
	}
	if !strings.Contains(qe.Error(), "quota exhausted until") {
		t.Fatalf("error string should mention quota exhausted until: %s", qe.Error())
	}
}
