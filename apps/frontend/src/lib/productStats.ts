/**
 * Product claims shown on the dashboard landing page.
 * Keep in sync with len(toolDefinitions()) in sdk/mcp (75 without Flowd, +6 when
 * MCP_FLOWD_ENABLED=true) and the marketing copy in site/.
 */
export const MCP_TOOLS = 75;
export const MCP_TOOLS_WITH_FLOWD = 81;
export const MCP_TRANSPORTS = 2;
export const DATABASE_BACKENDS = 3;
export const AWS_SERVICES = 4;

export const MCP_TOOL_GROUPS = [
  {
    label: "Sandbox",
    tools: [
      "create_session",
      "run_command",
      "upload_file",
      "read_file",
      "list_files",
      "whoami",
      "get_session_logs",
      "+more",
    ],
  },
  {
    label: "Verify & steps",
    tools: [
      "verify_checkpoint",
      "verify_controls",
      "verify_evidence",
      "declare_step",
      "http_fetch",
      "list_steps",
    ],
  },
  {
    label: "Browser & memory",
    tools: [
      "browser_navigate",
      "browser_screenshot",
      "browser_click",
      "memory_set",
      "memory_get",
      "+more",
    ],
  },
  {
    label: "Tasks & GitHub",
    tools: [
      "get_task",
      "update_task",
      "cancel_task",
      "run_github_repo",
      "github_post_comment",
    ],
  },
  {
    label: "AWS (opt-in)",
    tools: [
      "s3_put_object",
      "ssm_get_parameter",
      "sm_get_secret",
      "lambda_invoke",
      "+more",
    ],
  },
  {
    label: "Databases (opt-in)",
    tools: [
      "sqlite_query",
      "pg_query",
      "mongo_find",
      "mongo_generate_mongoose",
      "+more",
    ],
  },
] as const;
