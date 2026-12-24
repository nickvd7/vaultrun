package main

import (
	"context"
	"strings"
	"testing"
)

func TestMetaToolsStayClosedByDefault(t *testing.T) {
	t.Setenv("MCP_META_TOOLS", "")
	if metaToolsEnabled() {
		t.Fatal("meta tools enabled without MCP_META_TOOLS")
	}
	for _, tool := range listedToolDefinitions() {
		if tool.Name == "search_tools" || tool.Name == "call_tool" {
			t.Fatalf("%s listed while meta tools are off", tool.Name)
		}
	}
	srv := &server{}
	if _, err := srv.toolSearchTools(context.Background(), map[string]string{"query": "session"}); err == nil {
		t.Fatal("search_tools ran while meta tools are off")
	}
}

func TestMetaToolsSearchAndCall(t *testing.T) {
	t.Setenv("MCP_META_TOOLS", "true")
	listed := listedToolDefinitions()
	if len(listed) != 2 || listed[0].Name != "search_tools" || listed[1].Name != "call_tool" {
		t.Fatalf("listed %+v", listed)
	}
	if !toolHidden("create_session") || toolHidden("search_tools") {
		t.Fatal("catalog visibility is wrong")
	}
	srv := &server{}
	res, err := srv.toolSearchTools(context.Background(), map[string]string{"query": "create_session"})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	if len(res.Content) > 0 {
		got = res.Content[0].Text
	}
	if !strings.Contains(got, "create_session") {
		t.Fatalf("search missed create_session: %s", got)
	}
	if _, err := srv.toolCallTool(context.Background(), map[string]string{"name": "call_tool"}); err == nil {
		t.Fatal("call_tool called itself")
	}
}
