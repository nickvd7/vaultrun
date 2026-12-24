package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func newReplayCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "replay",
		Short: "Export a session as a regression case and simulate the policy",
	}
	cmd.AddCommand(newReplayExportCmd(), newReplaySimulateCmd())
	return cmd
}

func newReplayExportCmd() *cobra.Command {
	var (
		out  string
		save bool
		name string
	)
	cmd := &cobra.Command{
		Use:   "export <session-id>",
		Short: "Export a session's commands and steps as a regression case",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := newClient()
			var body any
			if save || name != "" {
				body = map[string]any{"save": true, "name": name}
			}
			var raw json.RawMessage
			if err := c.do("POST", "/api/v1/sessions/"+args[0]+"/export-case", body, &raw); err != nil {
				return err
			}
			if out == "" {
				fmt.Fprintln(cmd.OutOrStdout(), string(raw))
				return nil
			}
			if err := os.WriteFile(out, raw, 0o600); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s\n", out)
			return nil
		},
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "file to write (default stdout)")
	cmd.Flags().BoolVar(&save, "save", false, "also store the case for later simulation")
	cmd.Flags().StringVar(&name, "name", "", "name stored with --save")
	return cmd
}

func newReplaySimulateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "simulate",
		Short: "Replay the current command policy over saved regression cases",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if apiKey == "" {
				return errors.New("API key required")
			}
			c := newClient()
			var raw json.RawMessage
			if err := c.do("POST", "/api/v1/policies/simulate", map[string]any{}, &raw); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(raw))
			return nil
		},
	}
}
