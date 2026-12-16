package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"gorm.io/gorm"

	"github.com/yourorg/hr-api/config"
	"github.com/yourorg/hr-api/internal/app"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/logger"
	"github.com/yourorg/hr-api/internal/module/approval"
	"github.com/yourorg/hr-api/internal/module/attendance"
	"github.com/yourorg/hr-api/internal/module/audit"
	"github.com/yourorg/hr-api/internal/module/auth"
	"github.com/yourorg/hr-api/internal/module/billing"
	"github.com/yourorg/hr-api/internal/module/consent"
	"github.com/yourorg/hr-api/internal/module/employee"
	"github.com/yourorg/hr-api/internal/module/leave"
	"github.com/yourorg/hr-api/internal/module/notification"
	"github.com/yourorg/hr-api/internal/module/organization"
	"github.com/yourorg/hr-api/internal/module/overtime"
	"github.com/yourorg/hr-api/internal/module/payroll"
	"github.com/yourorg/hr-api/internal/module/platform"
	"github.com/yourorg/hr-api/internal/module/report"
	"github.com/yourorg/hr-api/internal/module/roster"
	"github.com/yourorg/hr-api/internal/module/tenant"
	"github.com/yourorg/hr-api/internal/notify"
	"github.com/yourorg/hr-api/internal/payment/doku"
	"github.com/yourorg/hr-api/internal/ratelimit"
	"github.com/yourorg/hr-api/internal/storage"
	"github.com/yourorg/hr-api/internal/tenancy"
)

func newServeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Start the HTTP API",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return serve(cmd.Context())
		},
	}
}

// Modules is the wired application: every HTTP module plus the services the CLI also uses.
type Modules struct {
	Handlers []app.Module
	Platform *platform.Service
	Billing  *billing.Service
}

// Build wires repositories, services and handlers (manual DI: explicit and greppable).
func Build(cfg config.Config, log *slog.Logger, db *gorm.DB) (*Modules, error) {
	merchantIssuer, err := authn.NewIssuer(tenancy.PortalMerchant, cfg.Auth.Merchant.JWTSecret, cfg.Auth.Merchant.AccessTTL)
	if err != nil {
		return nil, err
	}
	platformIssuer, err := authn.NewIssuer(tenancy.PortalPlatform, cfg.Auth.Platform.JWTSecret, cfg.Auth.Platform.AccessTTL)
	if err != nil {
		return nil, err
	}
	files, err := storage.NewLocal(cfg.Storage.LocalRoot)
	if err != nil {
		return nil, err
	}
	rule := func(r config.RateRule) ratelimit.Rule { return ratelimit.Rule{Max: r.Max, Window: r.Window} }
	perIP := ratelimit.NewMemory(rule(cfg.Auth.LoginPerIP))
	perAccount := ratelimit.NewMemory(rule(cfg.Auth.LoginPerAccount))
	signupLimit := ratelimit.NewMemory(rule(cfg.Auth.SignupPerIP))

	tx := database.NewTransactor(db)
	refresh := authn.NewGormRefreshStore(db)
	notifier, err := newNotifier(cfg, log, notification.NewGormRepository(db))
	if err != nil {
		return nil, err
	}

	auditSvc := audit.NewService(audit.NewGormRepository(db), log)
	platformSecurity, err := platform.NewSecurity(cfg.Auth.Platform)
	if err != nil {
		return nil, err
	}
	platformSvc := platform.NewService(platform.NewGormRepository(db), refresh, platformIssuer, perIP, perAccount, cfg.Auth.Platform, platformSecurity)

	tenantRepo := tenant.NewGormRepository(db)
	tenants := tenant.NewDirectory(tenantRepo, cfg.Tenant)
	authSvc := auth.NewService(auth.NewGormRepository(db), tenants, refresh, merchantIssuer, notifier, auditSvc,
		auth.Limiters{PerIP: perIP, PerAccount: perAccount, Forgot: signupLimit}, cfg.Auth)
	// Billing reads only a tenant's identity, plan and employee COUNT (tenant.Directory), writes the
	// platform audit trail in the same transaction as every change, and notifies tenant admins. It is
	// built before the merchant auth middleware, which gates paid modules by the tenant's plan.
	selfServe, gateway, err := newSelfServe(cfg, log)
	if err != nil {
		return nil, err
	}
	billingSvc := billing.NewService(billing.Deps{
		Repo: billing.NewGormRepository(db), Tx: tx, Tenants: tenants, Platform: platformSvc, Audit: auditSvc, Notifier: notifier, Log: log,
		Plans: tenants, Payments: billing.NewGormPaymentStore(db), Gateway: gateway, SelfServe: selfServe,
	})
	tenantSvc := tenant.NewService(tenantRepo, tx, authSvc, auditSvc, platformSvc, cfg.Tenant).WithTrialStarter(billingSvc)

	var checker authn.SessionChecker
	if cfg.Tenant.SessionCheck {
		checker = authSvc
	}
	merchantAuth := authn.Authenticate(merchantIssuer, checker, billing.FeatureGuard(billingSvc))
	platformAuth := authn.Authenticate(platformIssuer, platformSvc)

	depts, positions, locations := organization.NewGormRepositories(db)
	orgSvc := organization.NewService(depts, positions, locations, auditSvc)
	empSvc := employee.NewService(employee.NewGormRepository(db), tx, orgSvc, tenants, authSvc, auditSvc, files,
		employee.Config{ImportMaxRows: cfg.Tenant.ImportMaxRows, MaxUploadBytes: cfg.Storage.MaxUploadBytes})
	// Leave feeds approved leave to roster (leave_conflict warnings) and attendance (on_leave). The
	// Checker reads the leave tables directly, so it exists before the roster service that needs it,
	// and the leave service (which reads the roster schedule) is built after it: no cycle.
	leaveRepo := leave.NewGormRepository(db)
	leaveChecker := leave.NewChecker(leaveRepo)
	rosterSvc := roster.NewService(roster.NewGormRepository(db), tx, empSvc, tenants, leaveChecker, notifier, auditSvc)
	consentSvc := consent.NewService(consent.NewGormRepository(db))
	attSvc := attendance.NewService(attendance.Deps{
		Repo: attendance.NewGormRepository(db), Tx: tx, Employees: empSvc, Locations: orgSvc, Schedule: rosterSvc,
		Settings: tenants, Devices: authSvc, Leave: leaveChecker, Notifier: notifier, Audit: auditSvc,
		OfflineMaxAge: cfg.Tenant.OfflineMaxAge, Files: files, MaxPhotoBytes: cfg.Storage.MaxUploadBytes, Consents: consentSvc, RequireLocationConsent: cfg.Tenant.RequireLocationConsent,
	})
	leaveSvc := leave.NewService(leave.Deps{
		Repo: leaveRepo, Tx: tx, Employees: empSvc, Schedule: rosterSvc, Settings: tenants, Departments: orgSvc, Files: files,
		Notifier: notifier, Audit: auditSvc,
		Config: leave.Config{BackdateDays: cfg.Leave.BackdateDays, MaxRangeDays: cfg.Leave.MaxRangeDays, MaxUploadBytes: cfg.Storage.MaxUploadBytes},
	})
	// Overtime validates claims against attendance, rejects leave days through the same leave Checker
	// and reads the roster schedule; it is built last, after every service it depends on.
	overtimeSvc := overtime.NewService(overtime.Deps{
		Repo: overtime.NewGormRepository(db), Tx: tx, Employees: empSvc, Schedule: rosterSvc, Attendance: attSvc, Leave: leaveChecker,
		Settings: tenants, Departments: orgSvc, Notifier: notifier, Audit: auditSvc,
		Config: overtime.Config{RequestAheadDays: cfg.Overtime.RequestAheadDays, ClaimBackDays: cfg.Overtime.ClaimBackDays},
	})

	// The unified approval inbox (PRD 3.7) reads the module inboxes, so it is built after them.
	approvalSvc := approval.NewService(leaveSvc, overtimeSvc, attSvc)

	// Reports are read-only aggregates over the modules above, so they are built last.
	reportSvc := report.NewService(report.Deps{
		Repo: report.NewGormRepository(db), Employees: empSvc, Attendance: attSvc, Approvals: approvalSvc, Settings: tenants,
		Departments: orgSvc, Audit: auditSvc,
	})

	// Payroll reads employees, attendance, approved overtime and unpaid leave, so it is built last.
	// Statutory deductions (BPJS, PPh 21) are calculated from the tenant's own rule tables; the
	// calculation is off per tenant until a tenant admin switches it on (payroll_setting-like switch
	// in statutory_setting), so a tenant that never does keeps the plain stage 1-3 run.
	statRepo := payroll.NewGormStatutoryRepository(db)
	payrollSvc := payroll.NewService(payroll.Deps{
		Repo: payroll.NewGormRepository(db), Tx: tx, Employees: empSvc, Attendance: attSvc, Overtime: overtimeSvc,
		Leave: leave.NewUnpaidLeaveReader(leaveRepo), Settings: tenants, Audit: auditSvc, Statutory: payroll.NewRuleStatutory(statRepo), StatRepo: statRepo,
		Company: tenantSvc, Org: empSvc, Notifier: notifier, Log: log,
	})

	return &Modules{
		Platform: platformSvc,
		Billing:  billingSvc,
		Handlers: []app.Module{
			tenant.NewHandler(tenantSvc, merchantAuth, platformAuth, ratelimit.ByIP(signupLimit, "signup")),
			auth.NewHandler(authSvc, merchantAuth),
			platform.NewHandler(platformSvc, platformAuth),
			audit.NewHandler(auditSvc, merchantAuth),
			organization.NewHandler(orgSvc, merchantAuth),
			employee.NewHandler(empSvc, merchantAuth),
			roster.NewHandler(rosterSvc, merchantAuth),
			attendance.NewHandler(attSvc, merchantAuth),
			leave.NewHandler(leaveSvc, merchantAuth),
			overtime.NewHandler(overtimeSvc, merchantAuth),
			approval.NewHandler(approvalSvc, merchantAuth),
			report.NewHandler(reportSvc, merchantAuth),
			payroll.NewHandler(payrollSvc, merchantAuth),
			notification.NewHandler(notification.NewService(notification.NewGormRepository(db)), merchantAuth),
			consent.NewHandler(consentSvc, merchantAuth),
			billing.NewHandler(billingSvc, merchantAuth, platformAuth),
		},
	}, nil
}

// newNotifier builds the application notifier: the logging notifier wrapped by the Dispatcher
// (in-app store, plus FCM push and SMTP email when enabled in config).
func newNotifier(cfg config.Config, log *slog.Logger, repo notification.Repository) (notify.Notifier, error) {
	deps := notification.DispatcherDeps{Repo: repo, Inner: notify.NewLog(log, cfg.Notification.LogLinks), Log: log}
	if f := cfg.Notification.FCM; f.Enabled {
		creds, err := os.ReadFile(f.CredentialsFile) //nolint:gosec // operator-configured secret file
		if err != nil {
			return nil, fmt.Errorf("read notification.fcm.credentialsFile: %w", err)
		}
		deps.Push, err = notify.NewFCM(f.ProjectID, creds, nil)
		if err != nil {
			return nil, err
		}
		log.Info("push notifications enabled", "provider", "fcm")
	}
	if m := cfg.Notification.SMTP; m.Enabled {
		var err error
		deps.Email, err = notify.NewSMTP(notify.SMTPOptions{Host: m.Host, Port: m.Port, Username: m.Username, Password: m.Password, From: m.From, StartTLS: m.StartTLS})
		if err != nil {
			return nil, err
		}
		log.Info("email notifications enabled", "provider", "smtp")
	}
	return notification.NewDispatcher(deps), nil
}

// serve runs config → logger → database → modules → app → listen; on SIGINT/SIGTERM it shuts down gracefully.
func serve(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := logger.New(cfg.Logger.Level, cfg.Logger.Format)

	if cfg.Database.Main.AutoMigrate {
		if err := database.WithMigrator(ctx, cfg.Database.Main, "", func(m *database.Migrator) error { return m.Up(0) }); err != nil {
			return fmt.Errorf("auto-migrate: %w", err)
		}
		log.Info("database migrated", "schema", cfg.Database.Main.Schema)
	}
	db, err := database.Open(ctx, cfg.Database.Main, "")
	if err != nil {
		return err
	}
	defer func() { _ = database.Close(db) }()

	mods, err := Build(cfg, log, db)
	if err != nil {
		return err
	}
	srv := app.New(cfg, log, app.NewHealth(database.NewChecker(db)), mods.Handlers...)

	// ---- Lifecycle ----
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Listen() }()

	// The billing sweep runs every billing.jobs.interval until shutdown.
	jobsDone := make(chan struct{})
	jobsCtx, stopJobs := context.WithCancel(ctx)
	defer func() { stopJobs(); <-jobsDone }()
	go func() {
		defer close(jobsDone)
		if cfg.Billing.Jobs.Enabled {
			runBillingJobs(jobsCtx, log, mods.Billing, cfg.Billing.Jobs.Interval)
		}
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("server stopped: %w", err)
	case <-ctx.Done():
		log.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.Rest.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	log.Info("server stopped cleanly")
	return nil
}

// newSelfServe builds the self-serve billing rules and, when billing.doku.enabled, the DOKU SNAP client
// and the verifier for DOKU's notifications. Key files are read once at startup.
func newSelfServe(cfg config.Config, log *slog.Logger) (billing.SelfServeConfig, billing.Gateway, error) {
	b := cfg.Billing
	ss := billing.SelfServeConfig{FreePlanCode: b.FreePlanCode, EnterprisePlanCode: b.EnterprisePlanCode, GraceDays: b.RenewalGraceDays,
		CheckoutExpiry: b.CheckoutExpiry, OverageDueDays: b.OverageDueDays}
	d := b.Doku
	if !d.Enabled {
		return ss, nil, nil
	}
	keys := make([]string, 0, len(d.Banks))
	for k := range d.Banks {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		bank := d.Banks[k]
		if bank.PartnerServiceID == "" || bank.Channel == "" {
			continue
		}
		ss.Banks = append(ss.Banks, billing.Bank{Key: k, Name: bank.Name, Channel: bank.Channel, PartnerServiceID: bank.PartnerServiceID})
	}
	pemKey, err := os.ReadFile(d.PrivateKeyFile) //nolint:gosec // operator-configured secret file
	if err != nil {
		return ss, nil, fmt.Errorf("read billing.doku.privateKeyFile: %w", err)
	}
	key, err := doku.ParsePrivateKey(pemKey)
	if err != nil {
		return ss, nil, err
	}
	client, err := doku.New(doku.Options{BaseURL: d.APIBaseURL(), ClientID: d.ClientID, ClientSecret: d.ClientSecret, PrivateKey: key,
		HTTP: &http.Client{Timeout: d.Timeout}})
	if err != nil {
		return ss, nil, err
	}
	tokens, err := doku.NewTokenIssuer(d.NotificationTokenSecret, 15*time.Minute, nil)
	if err != nil {
		return ss, nil, err
	}
	ss.Notifications = billing.NotificationAuth{ClientID: d.ClientID, ClientSecret: d.ClientSecret, Tokens: tokens, VerifyToken: d.VerifyNotificationToken}
	if d.DokuPublicKeyFile != "" {
		pub, err := os.ReadFile(d.DokuPublicKeyFile) //nolint:gosec // operator-configured key file
		if err != nil {
			return ss, nil, fmt.Errorf("read billing.doku.dokuPublicKeyFile: %w", err)
		}
		if ss.Notifications.DokuPublicKey, err = doku.ParsePublicKey(pub); err != nil {
			return ss, nil, err
		}
	}
	log.Info("DOKU virtual account payments enabled", "environment", d.Environment, "banks", len(ss.Banks))
	return ss, client, nil
}

// runBillingJobs runs the billing sweep now and then every interval until ctx is cancelled.
func runBillingJobs(ctx context.Context, log *slog.Logger, svc *billing.Service, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		out, err := svc.RunJobs(ctx)
		switch {
		case err != nil:
			log.Error("billing sweep failed", "err", err)
		case len(out.Errors) > 0:
			log.Warn("billing sweep finished with errors", "errors", out.Errors)
		default:
			log.Info("billing sweep finished", "trials_ended", out.TrialsEnded, "lapsed", out.Lapsed, "overage_invoices", out.OverageInvoices,
				"virtual_accounts_expired", out.VAsExpired)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
