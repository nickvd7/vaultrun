package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func metaToolsEnabled() bool {
	return os.Getenv("MCP_META_TOOLS") == "true"
}

// listedToolDefinitions is what tools/list returns. With MCP_META_TOOLS=true
// the catalog stays closed: only search_tools and call_tool are listed.
func listedToolDefinitions() []mcpTool {
	if metaToolsEnabled() {
		return metaToolDefinitions()
	}
	return toolDefinitions()
}

func metaToolDefinitions() []mcpTool {
	return []mcpTool{
		{
			Name: "search_tools",
			Description: "Search the VaultRun tools by name or description. " +
				"Returns matching tool names. Call one with call_tool. " +
				"Listed only when MCP_META_TOOLS=true.",
			InputSchema: inputSchema{
				Type: "object",
				Properties: map[string]schemaProp{
					"query": {Type: "string", Description: "Words to match in a tool name or description. Empty lists the first matches."},
				},
			},
		},
		{
			Name: "call_tool",
			Description: "Call one VaultRun tool by name. Use search_tools to find the name. " +
				"arguments is the tool's own argument object. Listed only when MCP_META_TOOLS=true.",
			InputSchema: inputSchema{
				Type: "object",
				Properties: map[string]schemaProp{
					"name":      {Type: "string", Description: "Tool name from search_tools."},
					"arguments": {Type: "string", Description: "JSON object of arguments for that tool."},
				},
				Required: []string{"name"},
			},
		},
	}
}

func (s *server) toolSearchTools(_ context.Context, args map[string]string) (mcpToolResult, error) {
	if !metaToolsEnabled() {
		return mcpToolResult{}, fmt.Errorf("search_tools is off; set MCP_META_TOOLS=true")
	}
	query := strings.ToLower(strings.TrimSpace(args["query"]))
	type hit struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	var hits []hit
	for _, tool := range toolDefinitions() {
		text := strings.ToLower(tool.Name + " " + tool.Description)
		if query != "" && !strings.Contains(text, query) {
			continue
		}
		hits = append(hits, hit{Name: tool.Name, Description: tool.Description})
		if len(hits) == 20 {
			break
		}
	}
	raw, err := json.Marshal(map[string]any{"tools": hits})
	if err != nil {
		return mcpToolResult{}, err
	}
	return textResult(string(raw)), nil
}

func (s *server) toolCallTool(ctx context.Context, args map[string]string) (mcpToolResult, error) {
	if !metaToolsEnabled() {
		return mcpToolResult{}, fmt.Errorf("call_tool is off; set MCP_META_TOOLS=true")
	}
	name := strings.TrimSpace(args["name"])
	if name == "" || name == "call_tool" || name == "search_tools" {
		return mcpToolResult{}, fmt.Errorf("call_tool needs the name of another tool")
	}
	known := false
	for _, tool := range toolDefinitions() {
		if tool.Name == name {
			known = true
			break
		}
	}
	if !known {
		return mcpToolResult{}, fmt.Errorf("unknown tool %q", name)
	}
	raw := strings.TrimSpace(args["arguments"])
	if raw == "" {
		raw = "{}"
	}
	if !json.Valid([]byte(raw)) {
		return mcpToolResult{}, fmt.Errorf("arguments must be a JSON object")
	}
	return s.callTool(ctx, name, json.RawMessage(raw))
}

func toolHidden(name string) bool {
	if !metaToolsEnabled() {
		return false
	}
	return name != "search_tools" && name != "call_tool"
}
