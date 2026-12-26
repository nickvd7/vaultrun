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

func TestAnthropicMessagesURL(t *testing.T) {
	cases := map[string]string{
		"https://api.anthropic.com":    "https://api.anthropic.com/v1/messages",
		"https://api.anthropic.com/":   "https://api.anthropic.com/v1/messages",
		"https://api.anthropic.com/v1": "https://api.anthropic.com/v1/messages",
		"https://api.anthropic.com/v1/": "https://api.anthropic.com/v1/messages",
	}
	for in, want := range cases {
		if got := anthropicMessagesURL(in); got != want {
			t.Errorf("anthropicMessagesURL(%q)=%q want %q", in, got, want)
		}
	}
}

func TestAnthropicChatCompletion(t *testing.T) {
	const secret = "sk-ant-test-secret"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path=%s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("x-api-key") != secret {
			t.Errorf("x-api-key=%q", r.Header.Get("x-api-key"))
		}
		if r.Header.Get("anthropic-version") != anthropicVersion {
			t.Errorf("anthropic-version=%q", r.Header.Get("anthropic-version"))
		}
		if _, ok := r.Header["Authorization"]; ok {
			t.Error("must not send Authorization for Anthropic")
		}
		raw, _ := io.ReadAll(r.Body)
		var req anthropicRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Errorf("bad body: %v", err)
		}
		if req.System != "be helpful" {
			t.Errorf("system=%q", req.System)
		}
		if req.MaxTokens != 4096 {
			t.Errorf("max_tokens=%d", req.MaxTokens)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"msg_1","type":"message","role":"assistant","model":"claude-3-5-sonnet",
			"content":[{"type":"text","text":"hello from claude"}],
			"stop_reason":"end_turn",
			"usage":{"input_tokens":10,"output_tokens":4}
		}`))
	}))
	defer ts.Close()

	up := NewAnthropicUpstream(ts.URL, 5*time.Second, secret)
	resp, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model: "claude-3-5-sonnet",
		Messages: []ChatMessage{
			{Role: "system", Content: "be helpful"},
			{Role: "user", Content: "hi"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if messageContentString(resp) != "hello from claude" {
		t.Fatalf("content=%v", resp.Choices[0].Message.Content)
	}
	if resp.Choices[0].FinishReason != "stop" {
		t.Fatalf("finish=%s", resp.Choices[0].FinishReason)
	}
	if resp.Usage == nil || resp.Usage.TotalTokens != 14 {
		t.Fatalf("usage=%+v", resp.Usage)
	}
}

func TestAnthropicToolRoundTrip(t *testing.T) {
	const secret = "sk-ant-tools"
	step := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req anthropicRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		step++
		switch step {
		case 1:
			if len(req.Tools) != 1 || req.Tools[0].Name != "vaultrun_run_command" {
				t.Fatalf("tools=%+v", req.Tools)
			}
			_, _ = w.Write([]byte(`{
				"id":"msg_tool","role":"assistant","model":"claude",
				"content":[
					{"type":"text","text":"running"},
					{"type":"tool_use","id":"toolu_1","name":"vaultrun_run_command","input":{"command":"echo","args":["hi"]}}
				],
				"stop_reason":"tool_use"
			}`))
		case 2:
			// Expect merged tool_result as a single user turn.
			if len(req.Messages) < 2 {
				t.Fatalf("messages=%+v", req.Messages)
			}
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "user" {
				t.Fatalf("last role=%s", last.Role)
			}
			blocks, ok := last.Content.([]any)
			if !ok {
				// content may decode as []anthropicBlock via RawMessage path — re-decode
				b, _ := json.Marshal(last.Content)
				var parsed []anthropicBlock
				if err := json.Unmarshal(b, &parsed); err != nil {
					t.Fatalf("tool_result content type %T: %v", last.Content, err)
				}
				if len(parsed) != 1 || parsed[0].Type != "tool_result" || parsed[0].ToolUseID != "toolu_1" {
					t.Fatalf("blocks=%+v", parsed)
				}
				if parsed[0].Content != `{"ok":true}` {
					t.Fatalf("tool result content=%q", parsed[0].Content)
				}
			} else if len(blocks) == 0 {
				t.Fatal("empty tool_result blocks")
			}
			_, _ = w.Write([]byte(`{
				"id":"msg_final","role":"assistant","model":"claude",
				"content":[{"type":"text","text":"done"}],
				"stop_reason":"end_turn"
			}`))
		default:
			t.Fatalf("unexpected step %d body=%s", step, raw)
		}
	}))
	defer ts.Close()

	up := NewAnthropicUpstream(ts.URL, 5*time.Second, secret)

	resp1, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model: "claude",
		Messages: []ChatMessage{
			{Role: "user", Content: "run echo"},
		},
		Tools: []ToolDef{{
			Type: "function",
			Function: ToolFunction{
				Name:        "vaultrun_run_command",
				Description: "run",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}}}`),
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
	if tc.ID != "toolu_1" || tc.Type != "function" || tc.Function.Name != "vaultrun_run_command" {
		t.Fatalf("tool call=%+v", tc)
	}
	if !strings.Contains(tc.Function.Arguments, "echo") {
		t.Fatalf("args=%s", tc.Function.Arguments)
	}

	resp2, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model: "claude",
		Messages: []ChatMessage{
			{Role: "user", Content: "run echo"},
			{Role: "assistant", Content: "running", ToolCalls: []ToolCall{tc}},
			{Role: "tool", ToolCallID: tc.ID, Content: `{"ok":true}`},
		},
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFunction{Name: "vaultrun_run_command", Parameters: json.RawMessage(`{"type":"object"}`)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if messageContentString(resp2) != "done" {
		t.Fatalf("final=%v", resp2.Choices[0].Message.Content)
	}
}

func TestAnthropicErrorDoesNotLeakAPIKey(t *testing.T) {
	const secret = "sk-ant-leaky-never"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"type":"authentication_error","message":"invalid x-api-key"}}`))
	}))
	defer ts.Close()

	up := NewAnthropicUpstream(ts.URL, 5*time.Second, secret)
	_, err := up.ChatCompletions(context.Background(), ChatRequest{
		Model:    "claude",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("leaked key in error: %v", err)
	}
}

func TestOpenAIToAnthropicMergesAdjacentToolResults(t *testing.T) {
	req := openaiToAnthropic(ChatRequest{
		Model: "claude",
		Messages: []ChatMessage{
			{Role: "user", Content: "go"},
			{Role: "assistant", Content: "", ToolCalls: []ToolCall{
				{ID: "a", Type: "function", Function: FunctionCall{Name: "t1", Arguments: `{}`}},
				{ID: "b", Type: "function", Function: FunctionCall{Name: "t2", Arguments: `{"x":1}`}},
			}},
			{Role: "tool", ToolCallID: "a", Content: "ra"},
			{Role: "tool", ToolCallID: "b", Content: "rb"},
		},
	})
	if len(req.Messages) != 3 {
		t.Fatalf("want 3 messages (user, assistant, merged tool user), got %d: %+v", len(req.Messages), req.Messages)
	}
	last := req.Messages[2]
	if last.Role != "user" {
		t.Fatalf("role=%s", last.Role)
	}
	blocks, ok := last.Content.([]anthropicBlock)
	if !ok || len(blocks) != 2 {
		t.Fatalf("content=%T %+v", last.Content, last.Content)
	}
	if blocks[0].Type != "tool_result" || blocks[0].ToolUseID != "a" || blocks[0].Content != "ra" {
		t.Fatalf("block0=%+v", blocks[0])
	}
	if blocks[1].ToolUseID != "b" || blocks[1].Content != "rb" {
		t.Fatalf("block1=%+v", blocks[1])
	}
}
