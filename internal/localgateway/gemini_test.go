package localgateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGeminiGenerateURL(t *testing.T) {
	cases := []struct {
		base, model, want string
	}{
		{"https://generativelanguage.googleapis.com", "gemini-2.0-flash", "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.0-flash:generateContent"},
		{"https://generativelanguage.googleapis.com/v1beta", "gemini-2.0-flash", "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.0-flash:generateContent"},
		{"https://generativelanguage.googleapis.com/v1beta/", "models/gemini-1.5-pro", "https://generativelanguage.googleapis.com/v1beta/models/gemini-1.5-pro:generateContent"},
	}
	for _, tc := range cases {
		got := geminiGenerateURL(tc.base, tc.model)
		if got != tc.want {
			t.Errorf("geminiGenerateURL(%q,%q)=%q want %q", tc.base, tc.model, got, tc.want)
		}
	}
}

func TestGeminiChatCompletion(t *testing.T) {
	const secret = "AIza-test-secret"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, ":generateContent") {
			t.Errorf("path=%s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if !strings.Contains(r.URL.Path, "/v1beta/models/gemini-2.0-flash:generateContent") {
			t.Errorf("path=%s", r.URL.Path)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("API key must not be in query string: %q", r.URL.RawQuery)
		}
		if r.Header.Get("x-goog-api-key") != secret {
			t.Errorf("x-goog-api-key=%q", r.Header.Get("x-goog-api-key"))
		}
		raw, _ := io.ReadAll(r.Body)
		var req geminiRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		if req.SystemInstruction == nil || len(req.SystemInstruction.Parts) == 0 || req.SystemInstruction.Parts[0].Text != "sys" {
			t.Fatalf("system=%+v", req.SystemInstruction)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates":[{"content":{"role":"model","parts":[{"text":"hi from gemini"}]},"finishReason":"STOP"}],
			"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5,"totalTokenCount":8}
		}`))
	}))
	defer ts.Close()

	up := NewGeminiUpstream(ts.URL, 5*time.Second, secret)
	resp, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model: "gemini-2.0-flash",
		Messages: []ChatMessage{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "hello"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if messageContentString(resp) != "hi from gemini" {
		t.Fatalf("content=%v", resp.Choices[0].Message.Content)
	}
	if resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("finish=%s", resp.Choices[0].FinishReason)
	}
	if resp.Usage == nil || resp.Usage.TotalTokens != 8 {
		t.Fatalf("usage=%+v", resp.Usage)
	}
}

func TestGeminiToolRoundTrip(t *testing.T) {
	const secret = "AIza-tools"
	step := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req geminiRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		step++
		switch step {
		case 1:
			if len(req.Tools) != 1 || len(req.Tools[0].FunctionDeclarations) != 1 {
				t.Fatalf("tools=%+v", req.Tools)
			}
			if req.Tools[0].FunctionDeclarations[0].Name != "vaultrun_read_file" {
				t.Fatalf("decl=%+v", req.Tools[0].FunctionDeclarations[0])
			}
			_, _ = w.Write([]byte(`{
				"candidates":[{
					"content":{"role":"model","parts":[
						{"text":"reading"},
						{"functionCall":{"name":"vaultrun_read_file","args":{"path":"a.txt"}}}
					]},
					"finishReason":"STOP"
				}]
			}`))
		case 2:
			// Last content should be user with functionResponse.
			if len(req.Contents) < 2 {
				t.Fatalf("contents=%+v", req.Contents)
			}
			last := req.Contents[len(req.Contents)-1]
			if last.Role != "user" || len(last.Parts) == 0 || last.Parts[0].FunctionResponse == nil {
				t.Fatalf("last=%+v", last)
			}
			fr := last.Parts[0].FunctionResponse
			if fr.Name != "vaultrun_read_file" {
				t.Fatalf("functionResponse name=%q", fr.Name)
			}
			if fr.Response["result"] != "file body" && fr.Response["content"] == nil {
				// content was plain string → wrapped as {"result":"..."}
				if got, _ := fr.Response["result"].(string); got != "file body" {
					t.Fatalf("response=%+v", fr.Response)
				}
			}
			_, _ = w.Write([]byte(`{
				"candidates":[{"content":{"role":"model","parts":[{"text":"got it"}]},"finishReason":"STOP"}]
			}`))
		default:
			t.Fatalf("unexpected step %d", step)
		}
	}))
	defer ts.Close()

	up := NewGeminiUpstream(ts.URL, 5*time.Second, secret)
	resp1, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model:    "gemini-2.0-flash",
		Messages: []ChatMessage{{Role: "user", Content: "read a.txt"}},
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFunction{
				Name:       "vaultrun_read_file",
				Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"$schema":"http://json-schema.org/draft-07/schema#","additionalProperties":false}`),
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp1.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("finish=%s", resp1.Choices[0].FinishReason)
	}
	if len(resp1.Choices[0].Message.ToolCalls) != 1 {
		t.Fatalf("tool_calls=%+v", resp1.Choices[0].Message.ToolCalls)
	}
	tc := resp1.Choices[0].Message.ToolCalls[0]
	if tc.Type != "function" || tc.Function.Name != "vaultrun_read_file" || tc.ID == "" {
		t.Fatalf("tool call=%+v", tc)
	}
	if !strings.Contains(tc.Function.Arguments, "a.txt") {
		t.Fatalf("args=%s", tc.Function.Arguments)
	}

	resp2, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model: "gemini-2.0-flash",
		Messages: []ChatMessage{
			{Role: "user", Content: "read a.txt"},
			{Role: "assistant", Content: "reading", ToolCalls: []ToolCall{tc}},
			{Role: "tool", ToolCallID: tc.ID, Content: "file body"},
		},
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFunction{Name: "vaultrun_read_file", Parameters: json.RawMessage(`{"type":"object"}`)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if messageContentString(resp2) != "got it" {
		t.Fatalf("final=%v", resp2.Choices[0].Message.Content)
	}
}

func TestGeminiErrorDoesNotLeakAPIKey(t *testing.T) {
	const secret = "AIza-leaky-never-show"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("query must be empty, got %q", r.URL.RawQuery)
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"message":"API key not valid"}}`))
	}))
	defer ts.Close()

	up := NewGeminiUpstream(ts.URL, 5*time.Second, secret)
	_, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model:    "gemini-2.0-flash",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("leaked key: %v", err)
	}
}

func TestGeminiCleanParametersStripsUnsupported(t *testing.T) {
	raw := json.RawMessage(`{"type":"object","properties":{"x":{"type":"string"}},"$schema":"x","additionalProperties":false,"$defs":{}}`)
	m := geminiCleanParameters(raw)
	if _, ok := m["$schema"]; ok {
		t.Fatal("$schema should be stripped")
	}
	if _, ok := m["additionalProperties"]; ok {
		t.Fatal("additionalProperties should be stripped")
	}
	if _, ok := m["$defs"]; ok {
		t.Fatal("$defs should be stripped")
	}
	if m["type"] != "object" {
		t.Fatalf("type=%v", m["type"])
	}
}
