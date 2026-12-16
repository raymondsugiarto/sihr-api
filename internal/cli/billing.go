package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/logger"
	"github.com/yourorg/hr-api/internal/module/billing"
)

// newBillingCmd groups billing operations: `server billing seed-plans` and `server billing run-jobs`.
func newBillingCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "billing", Short: "Subscription billing operations"}
	cmd.AddCommand(newSeedPlansCmd(), newRunBillingJobsCmd())
	return cmd
}

// newRunBillingJobsCmd runs the billing sweep once (trial end, renewal lapse, expired virtual accounts,
// monthly overage, overdue marking). For an external scheduler; set billing.jobs.enabled=false then.
//
//	server billing run-jobs
func newRunBillingJobsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "run-jobs",
		Short: "Run the billing sweep once",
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
			out, err := mods.Billing.RunJobs(cmd.Context())
			if err != nil {
				return err
			}
			cmd.Printf("trials recorded %d, ended %d; past due %d; lapsed %d; virtual accounts expired %d; invoices expired %d; overage invoices %d; overdue marked %d\n",
				out.TrialsRecorded, out.TrialsEnded, out.PastDue, out.Lapsed, out.VAsExpired, out.InvoicesExpired, out.OverageInvoices, out.OverdueMarked)
			for _, e := range out.Errors {
				cmd.PrintErrln("error:", e)
			}
			return nil
		},
	}
}

// newSeedPlansCmd upserts the reference plan catalog (Gratis, Starter, Basic, Growth, Pro, Enterprise)
// and its launch prices by plan code. Idempotent and safe in production: run it after `db migrate up`
// on every deploy. It needs only the database config, not the HTTP secrets.
//
//	server billing seed-plans
func newSeedPlansCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "seed-plans",
		Short: "Create or update the plan catalog and its launch prices (idempotent)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return err
			}
			db, err := database.Open(cmd.Context(), cfg.Database.Main, "")
			if err != nil {
				return err
			}
			defer func() { _ = database.Close(db) }()
			out, err := billing.SeedCatalog(cmd.Context(), database.NewTransactor(db), billing.NewGormCatalogStore(db), time.Now())
			if err != nil {
				return err
			}
			cmd.Printf("plans: %d created, %d updated, %d unchanged; prices: %d created, %d updated, %d unchanged\n",
				out.PlansCreated, out.PlansUpdated, out.PlansUnchanged, out.PricesCreated, out.PricesUpdated, out.PricesUnchanged)
			return nil
		},
	}
}
