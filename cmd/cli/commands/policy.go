package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func newPolicyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "policy",
		Short: "Dry-run and compare command/file policies",
	}
	cmd.AddCommand(newPolicyCompareCmd())
	return cmd
}

func newPolicyCompareCmd() *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:   "compare",
		Short: "Compare a baseline policy to a candidate over scenarios",
		Long: `POST /api/v1/policies/compare with a JSON body.

The body needs baseline and candidate policy sources (use_current, mode, or
rego) plus scenarios. Example:

  {
    "baseline": {"use_current": true},
    "candidate": {"rego": "package vaultrun\n..."},
    "scenarios": [
      {"id": "shell", "group": "dangerous", "type": "command", "command": "bash"}
    ]
  }

Master API key required. Nothing is executed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if apiKey == "" {
				return errors.New("API key required")
			}
			if file == "" {
				return errors.New("--file is required (JSON compare request)")
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			var body any
			if err := json.Unmarshal(raw, &body); err != nil {
				return fmt.Errorf("invalid JSON in %s: %w", file, err)
			}
			c := newClient()
			var out json.RawMessage
			if err := c.do("POST", "/api/v1/policies/compare", body, &out); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(out))
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "JSON file with baseline, candidate, and scenarios")
	return cmd
}
