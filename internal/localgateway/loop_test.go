package localgateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunChatLoopExecutesToolThenFinishes(t *testing.T) {
	vr := newMockVR()
	up := &mockUpstream{
		responses: []*ChatResponse{
			{
				Choices: []ChatChoice{{
					Message: ChatMessage{
						Role: "assistant",
						ToolCalls: []ToolCall{{
							ID:   "call_1",
							Type: "function",
							Function: FunctionCall{
								Name:      toolRunCommand,
								Arguments: `{"command":"echo","args":["hi"]}`,
							},
						}},
					},
					FinishReason: "tool_calls",
				}},
			},
			{
				Choices: []ChatChoice{{
					Message:      ChatMessage{Role: "assistant", Content: "all good"},
					FinishReason: "stop",
				}},
			},
		},
	}
	g := New(testConfig(), vr, up)
	res, err := g.RunChatLoop(context.Background(), ChatRequest{
		Model:    "llama",
		Messages: []ChatMessage{{Role: "user", Content: "run echo"}},
	}, "conv-1", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionID == "" {
		t.Fatal("expected session id")
	}
	content, _ := res.Response.Choices[0].Message.Content.(string)
	if content != "all good" {
		t.Fatalf("got content %v", res.Response.Choices[0].Message.Content)
	}
	if vr.runs != 1 {
		t.Fatalf("expected 1 run, got %d", vr.runs)
	}
	// Upstream should have received injected tools.
	if len(up.calls) < 1 || len(up.calls[0].Tools) < 5 {
		t.Fatalf("expected injected tools, got %+v", up.calls)
	}
}

func TestRunChatLoopAllowsStreamFlag(t *testing.T) {
	g := New(testConfig(), newMockVR(), &mockUpstream{})
	res, err := g.RunChatLoop(context.Background(), ChatRequest{
		Model:    "llama",
		Stream:   true,
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stream {
		t.Fatal("expected Stream=true on result")
	}
}

func TestRunChatLoopCapsIterations(t *testing.T) {
	cfg := testConfig()
	cfg.MaxToolLoops = 2
	up := &mockUpstream{}
	// Always return a tool call.
	up.responses = []*ChatResponse{
		toolCallResp(), toolCallResp(), toolCallResp(),
	}
	g := New(cfg, newMockVR(), up)
	_, err := g.RunChatLoop(context.Background(), ChatRequest{
		Model:    "llama",
		Messages: []ChatMessage{{Role: "user", Content: "loop"}},
	}, "", "")
	if err == nil || !strings.Contains(err.Error(), "max tool loop") {
		t.Fatalf("expected loop limit, got %v", err)
	}
}

func toolCallResp() *ChatResponse {
	return &ChatResponse{
		Choices: []ChatChoice{{
			Message: ChatMessage{
				Role: "assistant",
				ToolCalls: []ToolCall{{
					ID:   "c",
					Type: "function",
					Function: FunctionCall{
						Name:      toolSessionInfo,
						Arguments: `{}`,
					},
				}},
			},
			FinishReason: "tool_calls",
		}},
	}
}

func TestRunChatLoopDisableToolsOmitsTools(t *testing.T) {
	cfg := testConfig()
	cfg.DisableTools = true
	up := &mockUpstream{}
	g := New(cfg, newMockVR(), up)
	res, err := g.RunChatLoop(context.Background(), ChatRequest{
		Model:    "gemma2",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
		Tools:    []ToolDef{{Type: "function", Function: ToolFunction{Name: "client_tool"}}},
		ToolChoice: "auto",
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.ToolsDisabled {
		t.Fatal("expected ToolsDisabled=true")
	}
	if len(up.calls) != 1 {
		t.Fatalf("calls=%d", len(up.calls))
	}
	if len(up.calls[0].Tools) != 0 {
		t.Fatalf("expected no tools upstream, got %d", len(up.calls[0].Tools))
	}
	if up.calls[0].ToolChoice != nil {
		t.Fatalf("expected nil tool_choice, got %#v", up.calls[0].ToolChoice)
	}
}

func TestRunChatLoopToolsUnsupportedFallbackOnce(t *testing.T) {
	up := &toolsFallbackUpstream{}
	g := New(testConfig(), newMockVR(), up)
	res, err := g.RunChatLoop(context.Background(), ChatRequest{
		Model:    "gemma2",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
		ToolChoice: "auto",
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.ToolsDisabled {
		t.Fatal("expected ToolsDisabled after fallback")
	}
	content, _ := res.Response.Choices[0].Message.Content.(string)
	if content != "plain chat ok" {
		t.Fatalf("content=%q", content)
	}
	if up.calls != 2 {
		t.Fatalf("expected exactly 2 upstream calls (tools then fallback), got %d", up.calls)
	}
	if up.withTools != 1 || up.withoutTools != 1 {
		t.Fatalf("withTools=%d withoutTools=%d", up.withTools, up.withoutTools)
	}
}

func TestRunChatLoopToolsUnsupportedNoInfiniteRetry(t *testing.T) {
	// Upstream always rejects — after one tools→no-tools retry, second failure surfaces.
	up := &alwaysToolsUnsupportedUpstream{}
	g := New(testConfig(), newMockVR(), up)
	_, err := g.RunChatLoop(context.Background(), ChatRequest{
		Model:    "smollm2",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	}, "", "")
	if err == nil {
		t.Fatal("expected upstream error after single fallback")
	}
	if !strings.Contains(err.Error(), "does not support tools") {
		t.Fatalf("err=%v", err)
	}
	if up.calls != 2 {
		t.Fatalf("expected 2 calls max, got %d (infinite retry?)", up.calls)
	}
}

func TestRunChatLoopNonTools400NotRetried(t *testing.T) {
	up := &mockUpstream{err: &UpstreamError{Status: 400, Body: `{"error":"context length exceeded"}`}}
	g := New(testConfig(), newMockVR(), up)
	_, err := g.RunChatLoop(context.Background(), ChatRequest{
		Model:    "llama",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	}, "", "")
	if err == nil {
		t.Fatal("expected error")
	}
	if len(up.calls) != 1 {
		t.Fatalf("must not retry unrelated 400s, got %d calls", len(up.calls))
	}
}

func TestRunChatLoopCommandWhitespaceSelfCorrects(t *testing.T) {
	vr := newMockVR()
	up := &mockUpstream{
		responses: []*ChatResponse{
			{
				Choices: []ChatChoice{{
					Message: ChatMessage{
						Role: "assistant",
						ToolCalls: []ToolCall{{
							ID:   "call_bad",
							Type: "function",
							Function: FunctionCall{
								Name:      toolRunCommand,
								Arguments: `{"command":"echo hello"}`,
							},
						}},
					},
					FinishReason: "tool_calls",
				}},
			},
			{
				Choices: []ChatChoice{{
					Message: ChatMessage{
						Role: "assistant",
						ToolCalls: []ToolCall{{
							ID:   "call_ok",
							Type: "function",
							Function: FunctionCall{
								Name:      toolRunCommand,
								Arguments: `{"command":"echo","args":["hello"]}`,
							},
						}},
					},
					FinishReason: "tool_calls",
				}},
			},
			{
				Choices: []ChatChoice{{
					Message:      ChatMessage{Role: "assistant", Content: "done after self-correct"},
					FinishReason: "stop",
				}},
			},
		},
	}
	g := New(testConfig(), vr, up)
	res, err := g.RunChatLoop(context.Background(), ChatRequest{
		Model:    "qwen",
		Messages: []ChatMessage{{Role: "user", Content: "echo hello"}},
	}, "conv-fix", "")
	if err != nil {
		t.Fatal(err)
	}
	content, _ := res.Response.Choices[0].Message.Content.(string)
	if content != "done after self-correct" {
		t.Fatalf("content=%q", content)
	}
	if vr.runs != 1 {
		t.Fatalf("expected exactly 1 successful run after self-correct, got %d", vr.runs)
	}
	// First tool result in the second upstream call's messages should carry the hint.
	if len(up.calls) < 2 {
		t.Fatalf("expected >=2 upstream calls, got %d", len(up.calls))
	}
	var hintFound bool
	for _, m := range up.calls[1].Messages {
		if m.Role != "tool" {
			continue
		}
		s, _ := m.Content.(string)
		if strings.Contains(s, `"command":"echo"`) && strings.Contains(s, "NO spaces") {
			hintFound = true
			break
		}
	}
	if !hintFound {
		t.Fatalf("expected whitespace hint in tool result messages: %+v", up.calls[1].Messages)
	}
}

func TestChatCompletionsSetsToolsDisabledHeader(t *testing.T) {
	cfg := testConfig()
	cfg.DisableTools = true
	g := New(cfg, newMockVR(), &mockUpstream{})
	ts := httptest.NewServer(g.Handler())
	defer ts.Close()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions", strings.NewReader(
		`{"model":"gemma2","messages":[{"role":"user","content":"hi"}]}`,
	))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+cfg.AuthToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if got := resp.Header.Get(headerToolsDisabled); got != "true" {
		t.Fatalf("%s=%q, want true", headerToolsDisabled, got)
	}
}

// toolsFallbackUpstream rejects the first tools-bearing request, then answers without tools.
type toolsFallbackUpstream struct {
	calls        int
	withTools    int
	withoutTools int
}

func (u *toolsFallbackUpstream) ChatCompletions(_ context.Context, req ChatRequest) (*ChatResponse, error) {
	u.calls++
	if len(req.Tools) > 0 || req.ToolChoice != nil {
		u.withTools++
		return nil, &UpstreamError{
			Status: http.StatusBadRequest,
			Body:   `{"error":"gemma2:2b does not support tools"}`,
		}
	}
	u.withoutTools++
	return &ChatResponse{
		Choices: []ChatChoice{{
			Message:      ChatMessage{Role: "assistant", Content: "plain chat ok"},
			FinishReason: "stop",
		}},
	}, nil
}

func (u *toolsFallbackUpstream) ListModels(context.Context) (*ModelsResponse, error) {
	return &ModelsResponse{Object: "list"}, nil
}

type alwaysToolsUnsupportedUpstream struct {
	calls int
}

func (u *alwaysToolsUnsupportedUpstream) ChatCompletions(_ context.Context, req ChatRequest) (*ChatResponse, error) {
	u.calls++
	_ = req
	return nil, &UpstreamError{
		Status: http.StatusBadRequest,
		Body:   `{"error":"smollm2 does not support tools"}`,
	}
}

func (u *alwaysToolsUnsupportedUpstream) ListModels(context.Context) (*ModelsResponse, error) {
	return &ModelsResponse{Object: "list"}, nil
}
