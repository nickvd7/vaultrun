package localgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// GeminiUpstream talks to the native Google Gemini generateContent API.
type GeminiUpstream struct {
	baseURL    string
	apiKey     string // x-goog-api-key; never logged or put in query strings
	httpClient *http.Client
}

// NewGeminiUpstream builds a native Gemini generateContent client.
func NewGeminiUpstream(baseURL string, timeout time.Duration, apiKey string) *GeminiUpstream {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "https://generativelanguage.googleapis.com"
	}
	return &GeminiUpstream{
		baseURL:    base,
		apiKey:     strings.TrimSpace(apiKey),
		httpClient: newUpstreamHTTPClient(timeout),
	}
}

func geminiGenerateURL(baseURL, model string) string {
	base := strings.TrimRight(baseURL, "/")
	base = strings.TrimSuffix(base, "/v1beta")
	model = strings.TrimSpace(model)
	model = strings.TrimPrefix(model, "models/")
	if model == "" {
		model = "gemini-2.0-flash"
	}
	return base + "/v1beta/models/" + url.PathEscape(model) + ":generateContent"
}

type geminiRequest struct {
	SystemInstruction *geminiContent       `json:"systemInstruction,omitempty"`
	Contents          []geminiContent      `json:"contents"`
	Tools             []geminiToolsWrapper `json:"tools,omitempty"`
	GenerationConfig  *geminiGenConfig     `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiPart struct {
	Text             string                  `json:"text,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
}

type geminiFunctionCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type geminiFunctionResponse struct {
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type geminiToolsWrapper struct {
	FunctionDeclarations []geminiFunctionDecl `json:"functionDeclarations"`
}

type geminiFunctionDecl struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type geminiGenConfig struct {
	Temperature     *float64 `json:"temperature,omitempty"`
	TopP            *float64 `json:"topP,omitempty"`
	MaxOutputTokens *int     `json:"maxOutputTokens,omitempty"`
}

type geminiResponse struct {
	Candidates []geminiCandidate `json:"candidates"`
	UsageMetadata *struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		TotalTokenCount      int `json:"totalTokenCount"`
	} `json:"usageMetadata,omitempty"`
}

type geminiCandidate struct {
	Content      geminiContent `json:"content"`
	FinishReason string        `json:"finishReason"`
}

// ChatCompletions translates OpenAI chat → Gemini generateContent → OpenAI chat.
func (u *GeminiUpstream) ChatCompletions(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	body, err := json.Marshal(openaiToGemini(req))
	if err != nil {
		return nil, fmt.Errorf("marshal gemini request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, geminiGenerateURL(u.baseURL, req.Model), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if u.apiKey != "" {
		httpReq.Header.Set("x-goog-api-key", u.apiKey)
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
	var gr geminiResponse
	if err := json.Unmarshal(raw, &gr); err != nil {
		return nil, fmt.Errorf("decode gemini response: %w", err)
	}
	return geminiToOpenAI(gr, req.Model), nil
}

// ListModels is not implemented for native Gemini (gateway falls back to default model).
func (u *GeminiUpstream) ListModels(ctx context.Context) (*ModelsResponse, error) {
	return nil, fmt.Errorf("list models not supported for gemini upstream")
}

func openaiToGemini(req ChatRequest) geminiRequest {
	names := toolNameByCallID(req.Messages)
	var systemParts []geminiPart
	var contents []geminiContent
	var pendingFnResponses []geminiPart

	flushFnResponses := func() {
		if len(pendingFnResponses) == 0 {
			return
		}
		contents = append(contents, geminiContent{Role: "user", Parts: pendingFnResponses})
		pendingFnResponses = nil
	}

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			flushFnResponses()
			if s := chatContentString(m.Content); s != "" {
				systemParts = append(systemParts, geminiPart{Text: s})
			}
		case "user":
			flushFnResponses()
			contents = append(contents, geminiContent{
				Role:  "user",
				Parts: []geminiPart{{Text: chatContentString(m.Content)}},
			})
		case "assistant":
			flushFnResponses()
			var parts []geminiPart
			if s := chatContentString(m.Content); s != "" {
				parts = append(parts, geminiPart{Text: s})
			}
			for _, tc := range m.ToolCalls {
				args := map[string]any{}
				_ = json.Unmarshal(parseJSONObject(tc.Function.Arguments), &args)
				parts = append(parts, geminiPart{
					FunctionCall: &geminiFunctionCall{
						Name: tc.Function.Name,
						Args: args,
					},
				})
			}
			if len(parts) == 0 {
				parts = []geminiPart{{Text: ""}}
			}
			contents = append(contents, geminiContent{Role: "model", Parts: parts})
		case "tool":
			name := names[m.ToolCallID]
			if name == "" {
				name = "unknown"
			}
			pendingFnResponses = append(pendingFnResponses, geminiPart{
				FunctionResponse: &geminiFunctionResponse{
					Name:     name,
					Response: geminiToolResponseMap(chatContentString(m.Content)),
				},
			})
		}
	}
	flushFnResponses()

	var tools []geminiToolsWrapper
	if len(req.Tools) > 0 {
		var decls []geminiFunctionDecl
		for _, t := range req.Tools {
			decls = append(decls, geminiFunctionDecl{
				Name:        t.Function.Name,
				Description: t.Function.Description,
				Parameters:  geminiCleanParameters(t.Function.Parameters),
			})
		}
		tools = []geminiToolsWrapper{{FunctionDeclarations: decls}}
	}

	out := geminiRequest{
		Contents: contents,
		Tools:    tools,
	}
	if len(systemParts) > 0 {
		out.SystemInstruction = &geminiContent{Parts: systemParts}
	}
	if req.Temperature != nil || req.TopP != nil || req.MaxTokens != nil {
		out.GenerationConfig = &geminiGenConfig{
			Temperature:     req.Temperature,
			TopP:            req.TopP,
			MaxOutputTokens: req.MaxTokens,
		}
	}
	return out
}

func geminiToolResponseMap(content string) map[string]any {
	content = strings.TrimSpace(content)
	if content == "" {
		return map[string]any{"result": ""}
	}
	var asMap map[string]any
	if err := json.Unmarshal([]byte(content), &asMap); err == nil {
		return asMap
	}
	var asAny any
	if err := json.Unmarshal([]byte(content), &asAny); err == nil {
		return map[string]any{"result": asAny}
	}
	return map[string]any{"result": content}
}

func geminiCleanParameters(raw json.RawMessage) map[string]any {
	if len(raw) == 0 || !json.Valid(raw) {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	// Gemini rejects some JSON Schema keywords used by OpenAI-style schemas.
	delete(m, "$schema")
	delete(m, "additionalProperties")
	delete(m, "$defs")
	delete(m, "definitions")
	if _, ok := m["type"]; !ok {
		m["type"] = "object"
	}
	return m
}

func geminiToOpenAI(gr geminiResponse, model string) *ChatResponse {
	var textParts []string
	var toolCalls []ToolCall
	finishReason := "stop"

	if len(gr.Candidates) > 0 {
		c := gr.Candidates[0]
		finishReason = mapGeminiFinishReason(c.FinishReason)
		for i, p := range c.Content.Parts {
			if p.Text != "" {
				textParts = append(textParts, p.Text)
			}
			if p.FunctionCall != nil {
				args := "{}"
				if p.FunctionCall.Args != nil {
					if b, err := json.Marshal(p.FunctionCall.Args); err == nil {
						args = string(b)
					}
				}
				toolCalls = append(toolCalls, ToolCall{
					ID:   "call_gemini_" + strconv.Itoa(i) + "_" + uuid.NewString()[:8],
					Type: "function",
					Function: FunctionCall{
						Name:      p.FunctionCall.Name,
						Arguments: args,
					},
				})
			}
		}
	}
	if len(toolCalls) > 0 && finishReason == "stop" {
		finishReason = "tool_calls"
	}

	var content any
	if joined := strings.Join(textParts, ""); joined != "" {
		content = joined
	}

	out := &ChatResponse{
		ID:      "chatcmpl-" + uuid.NewString(),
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
			FinishReason: finishReason,
		}},
	}
	if gr.UsageMetadata != nil {
		out.Usage = &Usage{
			PromptTokens:     gr.UsageMetadata.PromptTokenCount,
			CompletionTokens: gr.UsageMetadata.CandidatesTokenCount,
			TotalTokens:      gr.UsageMetadata.TotalTokenCount,
		}
	}
	return out
}

func mapGeminiFinishReason(reason string) string {
	switch strings.ToUpper(reason) {
	case "STOP", "":
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "OTHER", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
		return "content_filter"
	default:
		return "stop"
	}
}
