package cli

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/logger"
	"github.com/yourorg/hr-api/internal/module/platform"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// newPlatformCmd groups SaaS Admin Portal commands: `server platform create-user`.
func newPlatformCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "platform", Short: "SaaS Admin Portal administration"}
	cmd.AddCommand(newCreatePlatformUserCmd())
	cmd.AddCommand(newResetTwoFactorCmd())
	return cmd
}

// newResetTwoFactorCmd is the way back in when every super admin lost their authenticator and recovery
// codes. It needs database access, which is the point: only an operator can run it.
//
//	server platform reset-two-factor --email ops@example.com
func newResetTwoFactorCmd() *cobra.Command {
	var email string
	cmd := &cobra.Command{
		Use:   "reset-two-factor",
		Short: "Clear a platform user's second factor; the next sign-in enrolls a new one",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			log := logger.New(cfg.Logger.Level, cfg.Logger.Format)
			db, err := database.Open(cmd.Context(), cfg.Database.Main, "")
			if err != nil {
				return err
			}
			defer func() { _ = database.Close(db) }()
			mods, err := Build(cfg, log, db)
			if err != nil {
				return err
			}
			out, err := mods.Platform.ResetTwoFactorByEmail(cmd.Context(), email)
			if err != nil {
				return err
			}
			cmd.Printf("two-factor authentication cleared for %s (%s); they enroll again at the next sign-in\n", out.Email, out.ID)
			return nil
		},
	}
	cmd.Flags().StringVar(&email, "email", "", "email of the platform user (required)")
	_ = cmd.MarkFlagRequired("email")
	return cmd
}

// newCreatePlatformUserCmd bootstraps a platform staff account (the first super admin). The
// password is read from stdin so it never appears in shell history or process lists:
//
//	printf '%s' "$PASSWORD" | server platform create-user --email ops@example.com --name "Ops" --role super_admin
func newCreatePlatformUserCmd() *cobra.Command {
	var email, name, role string
	cmd := &cobra.Command{
		Use:   "create-user",
		Short: "Create a platform user (password read from stdin)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !tenancy.ValidPlatformRole(tenancy.Role(role)) {
				return fmt.Errorf("--role must be super_admin, support or finance")
			}
			line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			if err != nil && line == "" {
				return fmt.Errorf("read password from stdin: %w", err)
			}
			password := strings.TrimRight(line, "\r\n")
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			log := logger.New(cfg.Logger.Level, cfg.Logger.Format)
			db, err := database.Open(cmd.Context(), cfg.Database.Main, "")
			if err != nil {
				return err
			}
			defer func() { _ = database.Close(db) }()
			mods, err := Build(cfg, log, db)
			if err != nil {
				return err
			}
			out, err := mods.Platform.CreateUser(cmd.Context(), platform.CreateUserInput{
				Email: email, FullName: name, Role: tenancy.Role(role), Password: password,
			})
			if err != nil {
				return err
			}
			cmd.Printf("created platform user %s (%s, %s)\n", out.Email, out.ID, out.Role)
			return nil
		},
	}
	cmd.Flags().StringVar(&email, "email", "", "email (required)")
	cmd.Flags().StringVar(&name, "name", "", "full name (required)")
	cmd.Flags().StringVar(&role, "role", string(tenancy.RoleSuperAdmin), "super_admin | support | finance")
	_ = cmd.MarkFlagRequired("email")
	_ = cmd.MarkFlagRequired("name")
	return cmd
}
