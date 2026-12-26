package localgateway

import (
	"encoding/json"
	"strings"
)

// chatContentString coerces OpenAI message content (string or multipart) to text.
func chatContentString(content any) string {
	switch c := content.(type) {
	case nil:
		return ""
	case string:
		return c
	default:
		b, err := json.Marshal(c)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// parseJSONObject returns raw JSON for Anthropic/Gemini tool input.
// Invalid or empty input becomes {}.
func parseJSONObject(s string) json.RawMessage {
	s = strings.TrimSpace(s)
	if s == "" {
		return json.RawMessage(`{}`)
	}
	if json.Valid([]byte(s)) {
		var probe any
		if err := json.Unmarshal([]byte(s), &probe); err == nil {
			if _, ok := probe.(map[string]any); ok {
				return json.RawMessage(s)
			}
		}
	}
	return json.RawMessage(`{}`)
}

// toolNameByCallID maps OpenAI tool_call_id → function name from prior assistant turns.
func toolNameByCallID(messages []ChatMessage) map[string]string {
	out := make(map[string]string)
	for _, m := range messages {
		for _, tc := range m.ToolCalls {
			if tc.ID != "" {
				out[tc.ID] = tc.Function.Name
			}
		}
	}
	return out
}
