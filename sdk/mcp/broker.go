package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
)

func brokerEnabled() bool {
	return os.Getenv("MCP_BROKER") == "true"
}

func brokerSession(args map[string]string) (string, error) {
	sessionID := strings.TrimSpace(args["session_id"])
	if sessionID == "" {
		sessionID = strings.TrimSpace(os.Getenv("MCP_STEP_SESSION_ID"))
	}
	if sessionID == "" {
		return "", fmt.Errorf("session_id is required when MCP_BROKER=true")
	}
	return sessionID, nil
}

func brokerTicket(args map[string]string, body map[string]any) error {
	ticket, err := ticketFromArgs(args)
	if err != nil {
		return err
	}
	if ticket.StepID != "" {
		body["step_id"] = ticket.StepID
	}
	if ticket.CaseID != "" {
		body["case_id"] = ticket.CaseID
	}
	if ticket.StepArgs != nil {
		body["step_args"] = ticket.StepArgs
	}
	return nil
}

func (s *server) brokerCall(ctx context.Context, args map[string]string, path string, body map[string]any) (mcpToolResult, error) {
	sessionID, err := brokerSession(args)
	if err != nil {
		return mcpToolResult{}, err
	}
	if err := brokerTicket(args, body); err != nil {
		return mcpToolResult{}, err
	}
	text, err := s.client.Broker(ctx, sessionID, path, body)
	if err != nil {
		return mcpToolResult{}, err
	}
	return textResult(text), nil
}

func brokerSecret(envKey, fallback string) (string, error) {
	name := strings.TrimSpace(os.Getenv(envKey))
	if name == "" {
		name = fallback
	}
	if name == "" {
		return "", fmt.Errorf("%s is required when MCP_BROKER=true", envKey)
	}
	return name, nil
}

func (s *server) brokerS3(ctx context.Context, args map[string]string, operation string) (mcpToolResult, error) {
	access, err := brokerSecret("MCP_BROKER_S3_ACCESS_KEY_SECRET", "AWS_ACCESS_KEY_ID")
	if err != nil {
		return mcpToolResult{}, err
	}
	secret, err := brokerSecret("MCP_BROKER_S3_SECRET_KEY_SECRET", "AWS_SECRET_ACCESS_KEY")
	if err != nil {
		return mcpToolResult{}, err
	}
	body := map[string]any{
		"operation":         operation,
		"bucket":            args["bucket"],
		"key":               args["key"],
		"prefix":            args["prefix"],
		"content":           args["content"],
		"content_type":      args["content_type"],
		"access_key_secret": access,
		"secret_key_secret": secret,
	}
	if v := strings.TrimSpace(os.Getenv("MCP_BROKER_S3_SESSION_TOKEN_SECRET")); v != "" {
		body["session_token_secret"] = v
	}
	return s.brokerCall(ctx, args, "/s3", body)
}

func (s *server) brokerPG(ctx context.Context, args map[string]string, mode, sqlText string) (mcpToolResult, error) {
	secret, err := brokerSecret("MCP_BROKER_PG_SECRET", "PG_DSN")
	if err != nil {
		return mcpToolResult{}, err
	}
	return s.brokerCall(ctx, args, "/query", map[string]any{
		"secret": secret,
		"mode":   mode,
		"sql":    sqlText,
	})
}

func (s *server) brokerMongo(ctx context.Context, args map[string]string, operation string) (mcpToolResult, error) {
	secret, err := brokerSecret("MCP_BROKER_MONGO_SECRET", "MONGO_URI")
	if err != nil {
		return mcpToolResult{}, err
	}
	dbName := strings.TrimSpace(os.Getenv("MCP_MONGO_DB"))
	if dbName == "" {
		dbName = "test"
	}
	body := map[string]any{
		"secret":     secret,
		"operation":  operation,
		"database":   dbName,
		"collection": args["collection"],
		"filter":     args["filter"],
		"document":   args["document"],
		"update":     args["update"],
		"pipeline":   args["pipeline"],
		"many":       args["many"] == "true",
	}
	return s.brokerCall(ctx, args, "/mongo", body)
}

var identRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func brokerPGSchemaSQL(schema, table string) (string, error) {
	if schema == "" {
		schema = "public"
	}
	if !identRE.MatchString(schema) {
		return "", fmt.Errorf("invalid schema")
	}
	sqlText := "SELECT table_name, column_name, data_type, is_nullable, column_default FROM information_schema.columns WHERE table_schema = '" + schema + "'"
	if table != "" {
		if !identRE.MatchString(table) {
			return "", fmt.Errorf("invalid table")
		}
		sqlText += " AND table_name = '" + table + "'"
	}
	sqlText += " ORDER BY table_name, ordinal_position"
	return sqlText, nil
}
