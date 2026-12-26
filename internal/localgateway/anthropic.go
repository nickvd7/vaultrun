package localgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

const anthropicVersion = "2023-06-01"
const anthropicDefaultMaxTokens = 4096

// AnthropicUpstream talks to the native Anthropic Messages API.
type AnthropicUpstream struct {
	baseURL    string
	apiKey     string // x-api-key; never logged
	httpClient *http.Client
}

// NewAnthropicUpstream builds a native Anthropic Messages client.
func NewAnthropicUpstream(baseURL string, timeout time.Duration, apiKey string) *AnthropicUpstream {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "https://api.anthropic.com"
	}
	return &AnthropicUpstream{
		baseURL:    base,
		apiKey:     strings.TrimSpace(apiKey),
		httpClient: newUpstreamHTTPClient(timeout),
	}
}

func anthropicMessagesURL(baseURL string) string {
	base := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(base, "/v1") {
		return base + "/messages"
	}
	return base + "/v1/messages"
}

type anthropicRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
	Temperature *float64           `json:"temperature,omitempty"`
	TopP        *float64           `json:"top_p,omitempty"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // string or []anthropicBlock
}

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"` // tool_result content
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicResponse struct {
	ID         string           `json:"id"`
	Type       string           `json:"type"`
	Role       string           `json:"role"`
	Model      string           `json:"model"`
	Content    []anthropicBlock `json:"content"`
	StopReason string           `json:"stop_reason"`
	Usage      *struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage,omitempty"`
}

// ChatCompletions translates OpenAI chat → Anthropic Messages → OpenAI chat.
func (u *AnthropicUpstream) ChatCompletions(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	body, err := json.Marshal(openaiToAnthropic(req))
	if err != nil {
		return nil, fmt.Errorf("marshal anthropic request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, anthropicMessagesURL(u.baseURL), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("anthropic-version", anthropicVersion)
	if u.apiKey != "" {
		httpReq.Header.Set("x-api-key", u.apiKey)
	}

	resp, err := u.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("upstream request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("read upstream response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("upstream status %d: %s", resp.StatusCode, truncate(string(raw), 512))
	}
	var ar anthropicResponse
	if err := json.Unmarshal(raw, &ar); err != nil {
		return nil, fmt.Errorf("decode anthropic response: %w", err)
	}
	return anthropicToOpenAI(ar, req.Model), nil
}

// ListModels is not implemented for native Anthropic (gateway falls back to default model).
func (u *AnthropicUpstream) ListModels(ctx context.Context) (*ModelsResponse, error) {
	return nil, fmt.Errorf("list models not supported for anthropic upstream")
}

func openaiToAnthropic(req ChatRequest) anthropicRequest {
	maxTokens := anthropicDefaultMaxTokens
	if req.MaxTokens != nil && *req.MaxTokens > 0 {
		maxTokens = *req.MaxTokens
	}

	var systemParts []string
	var messages []anthropicMessage
	var pendingToolResults []anthropicBlock

	flushToolResults := func() {
		if len(pendingToolResults) == 0 {
			return
		}
		messages = append(messages, anthropicMessage{
			Role:    "user",
			Content: pendingToolResults,
		})
		pendingToolResults = nil
	}

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			flushToolResults()
			if s := chatContentString(m.Content); s != "" {
				systemParts = append(systemParts, s)
			}
		case "user":
			flushToolResults()
			messages = append(messages, anthropicMessage{
				Role:    "user",
				Content: chatContentString(m.Content),
			})
		case "assistant":
			flushToolResults()
			if len(m.ToolCalls) == 0 {
				messages = append(messages, anthropicMessage{
					Role:    "assistant",
					Content: chatContentString(m.Content),
				})
				continue
			}
			var blocks []anthropicBlock
			if s := chatContentString(m.Content); s != "" {
				blocks = append(blocks, anthropicBlock{Type: "text", Text: s})
			}
			for _, tc := range m.ToolCalls {
				id := tc.ID
				if id == "" {
					id = "toolu_" + uuid.NewString()
				}
				blocks = append(blocks, anthropicBlock{
					Type:  "tool_use",
					ID:    id,
					Name:  tc.Function.Name,
					Input: parseJSONObject(tc.Function.Arguments),
				})
			}
			messages = append(messages, anthropicMessage{Role: "assistant", Content: blocks})
		case "tool":
			pendingToolResults = append(pendingToolResults, anthropicBlock{
				Type:      "tool_result",
				ToolUseID: m.ToolCallID,
				Content:   chatContentString(m.Content),
			})
		}
	}
	flushToolResults()

	var tools []anthropicTool
	for _, t := range req.Tools {
		schema := t.Function.Parameters
		if len(schema) == 0 || !json.Valid(schema) {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		tools = append(tools, anthropicTool{
			Name:        t.Function.Name,
			Description: t.Function.Description,
			InputSchema: schema,
		})
	}

	out := anthropicRequest{
		Model:       req.Model,
		MaxTokens:   maxTokens,
		System:      strings.Join(systemParts, "\n\n"),
		Messages:    messages,
		Tools:       tools,
		Temperature: req.Temperature,
		TopP:        req.TopP,
	}
	return out
}

func anthropicToOpenAI(ar anthropicResponse, fallbackModel string) *ChatResponse {
	var textParts []string
	var toolCalls []ToolCall
	for _, b := range ar.Content {
		switch b.Type {
		case "text":
			if b.Text != "" {
				textParts = append(textParts, b.Text)
			}
		case "tool_use":
			args := "{}"
			if len(b.Input) > 0 {
				args = string(b.Input)
			}
			id := b.ID
			if id == "" {
				id = "toolu_" + uuid.NewString()
			}
			toolCalls = append(toolCalls, ToolCall{
				ID:   id,
				Type: "function",
				Function: FunctionCall{
					Name:      b.Name,
					Arguments: args,
				},
			})
		}
	}

	var content any
	if joined := strings.Join(textParts, ""); joined != "" {
		content = joined
	}

	finish := mapAnthropicStopReason(ar.StopReason, len(toolCalls) > 0)
	model := ar.Model
	if model == "" {
		model = fallbackModel
	}

	out := &ChatResponse{
		ID:      ar.ID,
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   model,
		Choices: []ChatChoice{{
			Index: 0,
			Message: ChatMessage{
				Role:      "assistant",
				Content:   content,
				ToolCalls: toolCalls,
			},
			FinishReason: finish,
		}},
	}
	if ar.Usage != nil {
		out.Usage = &Usage{
			PromptTokens:     ar.Usage.InputTokens,
			CompletionTokens: ar.Usage.OutputTokens,
			TotalTokens:      ar.Usage.InputTokens + ar.Usage.OutputTokens,
		}
	}
	if out.ID == "" {
		out.ID = "chatcmpl-" + uuid.NewString()
	}
	return out
}

func mapAnthropicStopReason(reason string, hasTools bool) string {
	switch reason {
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	case "end_turn", "stop_sequence":
		return "stop"
	default:
		if hasTools {
			return "tool_calls"
		}
		if reason == "" {
			return "stop"
		}
		return reason
	}
}
