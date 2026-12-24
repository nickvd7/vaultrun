package commands

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/nickvd7/vaultrun/internal/audit"
)

func newActingUserCmd() *cobra.Command {
	var (
		user string
		ttl  time.Duration
	)
	cmd := &cobra.Command{
		Use:   "acting-user",
		Short: "Sign a claim that names the person an agent acts for",
	}
	sign := &cobra.Command{
		Use:   "sign",
		Short: "Print a signed acting-user claim for X-VaultRun-Acting-User",
		RunE: func(cmd *cobra.Command, args []string) error {
			secret := os.Getenv("ACTING_USER_SECRET")
			claim, err := audit.SignActingUser(secret, user, time.Now().Add(ttl))
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), claim)
			return nil
		},
	}
	sign.Flags().StringVar(&user, "user", "", "Person the agent acts for")
	sign.Flags().DurationVar(&ttl, "ttl", time.Hour, "How long the claim stays valid (at most 24h)")
	_ = sign.MarkFlagRequired("user")
	cmd.AddCommand(sign)
	return cmd
}
