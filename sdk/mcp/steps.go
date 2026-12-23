// MCP declare_step / list_steps — business steps checked by the step policy.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

func stepsToolDefinitions() []mcpTool {
	return []mcpTool{
		{
			Name: "declare_step",
			Description: "Declare the business step you are about to take (e.g. 'assess claim', " +
				"'pay out') BEFORE doing it. VaultRun asks the step policy whether this step may " +
				"happen now in this case and records the decision in the audit chain. If the result " +
				"is DENIED you must not carry out the step; details may list the allowed next steps. " +
				"If it is AWAITING APPROVAL a person must approve the step first: do not carry it out " +
				"now; declare the same step again later. " +
				"Calls POST /api/v1/sessions/:id/steps.",
			InputSchema: inputSchema{
				Type: "object",
				Properties: map[string]schemaProp{
					"session_id": {
						Type:        "string",
						Description: "Session ID the agent works in.",
					},
					"activity": {
						Type:        "string",
						Description: "Name or id of the process activity (as in the approved process model).",
					},
					"case_id": {
						Type:        "string",
						Description: "Optional case the step belongs to (claim number, invoice id). Defaults to the session.",
					},
					"args_json": {
						Type:        "string",
						Description: "Optional JSON object with step inputs the policy may use (e.g. {\"amount\": 1200}).",
					},
				},
				Required: []string{"session_id", "activity"},
			},
		},
		{
			Name: "http_fetch",
			Description: "Call an HTTPS URL from the VaultRun API, not from the sandbox. " +
				"The host must be in the session allowed_hosts. A named secret is attached by the API " +
				"and redacted from the response. Spends step_id when STEP_ENFORCE is on.",
			InputSchema: inputSchema{
				Type: "object",
				Properties: map[string]schemaProp{
					"session_id":     {Type: "string", Description: "Session ID."},
					"url":            {Type: "string", Description: "HTTPS URL to call."},
					"method":         {Type: "string", Description: "HTTP method. Default GET."},
					"body":           {Type: "string", Description: "Request body."},
					"headers_json":   {Type: "string", Description: "JSON object of request headers."},
					"secret":         {Type: "string", Description: "Secret name the API attaches; never returned."},
					"secret_header":  {Type: "string", Description: "Header for the secret. Default Authorization Bearer."},
					"step_id":        {Type: "string", Description: "Allowed unused step to spend. Required when STEP_ENFORCE is on."},
					"case_id":        {Type: "string", Description: "Case id that must match the step."},
					"step_args_json": {Type: "string", Description: "JSON object that must match the step args."},
				},
				Required: []string{"session_id", "url"},
			},
		},
		{
			Name:        "list_steps",
			Description: "List declared business steps and their decisions for a session (optionally one case). Calls GET /api/v1/sessions/:id/steps.",
			InputSchema: inputSchema{
				Type: "object",
				Properties: map[string]schemaProp{
					"session_id": {Type: "string", Description: "Session ID."},
					"case_id":    {Type: "string", Description: "Optional case filter."},
				},
				Required: []string{"session_id"},
			},
		},
	}
}

func (s *server) toolDeclareStep(ctx context.Context, args map[string]string) (mcpToolResult, error) {
	sessionID := strings.TrimSpace(args["session_id"])
	activity := strings.TrimSpace(args["activity"])
	if sessionID == "" || activity == "" {
		return mcpToolResult{}, fmt.Errorf("session_id and activity are required")
	}
	body := map[string]any{"activity": activity}
	if v := strings.TrimSpace(args["case_id"]); v != "" {
		body["case_id"] = v
	}
	if v := strings.TrimSpace(args["args_json"]); v != "" {
		var a map[string]any
		if err := json.Unmarshal([]byte(v), &a); err != nil {
			return mcpToolResult{}, fmt.Errorf("args_json must be a JSON object: %w", err)
		}
		body["args"] = a
	}

	resp, err := s.client.do(ctx, http.MethodPost, "/api/v1/sessions/"+url.PathEscape(sessionID)+"/steps", body)
	if err != nil {
		return mcpToolResult{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var result map[string]any
	if json.Unmarshal(raw, &result) != nil {
		return mcpToolResult{}, fmt.Errorf("API error %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	// 403 with an "allowed" field is a policy decision, not a transport error.
	allowed, hasDecision := result["allowed"].(bool)
	if !hasDecision {
		if e, _ := result["error"].(string); e != "" {
			return mcpToolResult{}, fmt.Errorf("API error %d: %s", resp.StatusCode, e)
		}
		return mcpToolResult{}, fmt.Errorf("API error %d", resp.StatusCode)
	}
	pretty, _ := json.MarshalIndent(result, "", "  ")
	if pending, _ := result["approval_required"].(bool); pending && !allowed {
		reason, _ := result["reason"].(string)
		r := textResult(fmt.Sprintf("declare_step: AWAITING APPROVAL — do not perform %q yet; a person must approve it. "+
			"Declare the same step again once it is approved. Reason: %s\n%s", activity, reason, pretty))
		r.IsError = true
		return r, nil
	}
	if !allowed {
		reason, _ := result["reason"].(string)
		r := textResult(fmt.Sprintf("declare_step: DENIED — do not perform %q. Reason: %s\n%s", activity, reason, pretty))
		r.IsError = true
		return r, nil
	}
	return textResult(fmt.Sprintf("declare_step: ALLOWED\n%s", pretty)), nil
}

func (s *server) consumeMCPStep(ctx context.Context, args map[string]string, effect string) error {
	sessionID := strings.TrimSpace(args["session_id"])
	if sessionID == "" {
		sessionID = strings.TrimSpace(os.Getenv("MCP_STEP_SESSION_ID"))
	}
	ticket, err := ticketFromArgs(args)
	if err != nil {
		return err
	}
	if ticket.StepID == "" && os.Getenv("MCP_REQUIRE_STEP") != "true" {
		return nil
	}
	if sessionID == "" || ticket.StepID == "" {
		return fmt.Errorf("session_id and step_id are required to spend a step")
	}
	return s.client.UseStep(ctx, sessionID, ticket, effect)
}

func (s *server) toolHTTPFetch(ctx context.Context, args map[string]string) (mcpToolResult, error) {
	sessionID := strings.TrimSpace(args["session_id"])
	rawURL := strings.TrimSpace(args["url"])
	if sessionID == "" || rawURL == "" {
		return mcpToolResult{}, fmt.Errorf("session_id and url are required")
	}
	ticket, err := ticketFromArgs(args)
	if err != nil {
		return mcpToolResult{}, err
	}
	body := map[string]any{"url": rawURL, "method": coalesce(args["method"], "GET"), "body": args["body"]}
	if ticket.StepID != "" {
		body["step_id"] = ticket.StepID
	}
	if ticket.CaseID != "" {
		body["case_id"] = ticket.CaseID
	}
	if ticket.StepArgs != nil {
		body["step_args"] = ticket.StepArgs
	}
	if v := strings.TrimSpace(args["secret"]); v != "" {
		body["secret"] = v
	}
	if v := strings.TrimSpace(args["secret_header"]); v != "" {
		body["secret_header"] = v
	}
	if v := args["headers_json"]; v != "" {
		var h map[string]string
		if err := json.Unmarshal([]byte(v), &h); err != nil {
			return mcpToolResult{}, fmt.Errorf("headers_json must be a JSON object: %w", err)
		}
		body["headers"] = h
	}
	out, err := s.client.Fetch(ctx, sessionID, body)
	if err != nil {
		return mcpToolResult{}, err
	}
	pretty, _ := json.MarshalIndent(out, "", "  ")
	return textResult(string(pretty)), nil
}

func (s *server) toolListSteps(ctx context.Context, args map[string]string) (mcpToolResult, error) {
	sessionID := strings.TrimSpace(args["session_id"])
	if sessionID == "" {
		return mcpToolResult{}, fmt.Errorf("session_id is required")
	}
	path := "/api/v1/sessions/" + url.PathEscape(sessionID) + "/steps"
	if v := strings.TrimSpace(args["case_id"]); v != "" {
		path += "?case_id=" + url.QueryEscape(v)
	}
	var result map[string]any
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, &result); err != nil {
		return mcpToolResult{}, err
	}
	pretty, _ := json.MarshalIndent(result, "", "  ")
	return textResult(string(pretty)), nil
}
