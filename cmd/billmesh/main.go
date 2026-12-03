package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/tociva/billmesh/internal/app"
	"github.com/tociva/billmesh/internal/auth"
	"github.com/tociva/billmesh/internal/bff"
	"github.com/tociva/billmesh/internal/config"
	"github.com/tociva/billmesh/internal/database"
	"github.com/tociva/billmesh/internal/delegationprofiles"
)

func main() {
	if err := run(); err != nil {
		slog.Error("billmesh stopped", "error", err)
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) < 2 {
		return errors.New("usage: billmesh api|worker|migrate|healthcheck")
	}
	if os.Args[1] == "healthcheck" {
		if len(os.Args) != 3 {
			return errors.New("usage: billmesh healthcheck URL")
		}
		return healthcheck(os.Args[2])
	}
	if err := loadEnvironment(); err != nil {
		return err
	}
	if os.Args[1] == "migrate" {
		databaseURL, err := config.LoadDatabaseURL()
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		command := "up"
		if len(os.Args) > 2 {
			command = os.Args[2]
		}
		return database.Migrate(ctx, databaseURL, command)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if os.Args[1] == "api" {
		if err := validateAPIAuthConfig(cfg); err != nil {
			return err
		}
	}
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	switch os.Args[1] {
	case "api":
		profiles, err := delegationprofiles.NewCachedResolver(
			delegationprofiles.NewPostgreSQLLoader(pool),
			cfg.DelegationProfileRefreshInterval,
			cfg.DelegationProfileMaxStaleness,
		)
		if err != nil {
			return fmt.Errorf("configure delegation client profiles: %w", err)
		}
		if err := profiles.Refresh(ctx); err != nil {
			return fmt.Errorf("load delegation client profiles: %w", err)
		}
		go profiles.Run(ctx, func(err error) {
			slog.Error("refresh delegation client profiles", "error", err)
		})
		verifier := auth.NewDelegationVerifier(cfg.DelegationIssuer, cfg.DelegationAudience, cfg.DelegationDiscoveryURL, profiles, nil)
		api := app.NewAPI(pool, verifier, nil)
		api.ConfigureRazorpay(cfg.Razorpay)
		if err := api.ConfigureHostedCheckout(cfg.HostedCheckout); err != nil {
			return fmt.Errorf("configure hosted checkout: %w", err)
		}
		if staticDir := os.Getenv("CHECKOUT_STATIC_DIR"); cfg.HostedCheckout.Enabled && staticDir != "" {
			checkoutURL, err := url.Parse(cfg.HostedCheckout.BaseURL)
			if err != nil {
				return fmt.Errorf("configure checkout web: %w", err)
			}
			checkoutHost := strings.TrimSpace(os.Getenv("BILLMESH_CHECKOUT_PUBLIC_HOST"))
			if checkoutHost == "" {
				checkoutHost = checkoutURL.Hostname()
			}
			assetOrigin := strings.TrimSpace(os.Getenv("CHECKOUT_ASSET_ORIGIN"))
			if assetOrigin == "" {
				assetOrigin = "https://assets.billme.sh"
			}
			releaseID := strings.TrimSpace(os.Getenv("CHECKOUT_RELEASE_ID"))
			if releaseID == "" {
				releaseID = "unknown"
			}
			if err := api.ConfigureCheckoutWeb(app.CheckoutWebConfig{
				APIHost: strings.TrimSpace(os.Getenv("BILLMESH_API_PUBLIC_HOST")), CheckoutHost: checkoutHost,
				StaticDir: staticDir, AssetOrigin: assetOrigin, ReleaseID: releaseID, APIBaseURL: cfg.HostedCheckout.BaseURL,
			}); err != nil {
				return fmt.Errorf("configure checkout web: %w", err)
			}
		}
		managers := make([]*bff.Manager, 0, len(cfg.BFF.Realms))
		for _, realm := range cfg.BFF.Realms {
			browserVerifier := auth.NewJWKSVerifier(realm.Issuer, realm.Audience, nil)
			if realm.Realm == "admin" {
				browserVerifier = auth.NewOIDCJWKSVerifier(realm.Issuer, realm.Audience, nil)
			}
			manager, err := bff.New(realm, pool, browserVerifier, nil)
			if err != nil {
				return fmt.Errorf("configure %s BFF: %w", realm.Realm, err)
			}
			managers = append(managers, manager)
		}
		browser, err := bff.NewRouter(managers...)
		if err != nil {
			return fmt.Errorf("configure BFF router: %w", err)
		}
		api.ConfigureBrowserAuth(browser)
		api.ConfigureRequestLimits(cfg.AuthFailuresPerMinute, cfg.MutationRatePerSecond, cfg.MutationBurst)
		if _, err := startMetricsServer(ctx, cfg.MetricsAddr, api.MetricsHandler()); err != nil {
			return err
		}
		server := newAPIServer(cfg.HTTPAddr, api.Handler())
		go func() {
			<-ctx.Done()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdownCtx)
		}()
		slog.Info("API listening", "address", cfg.HTTPAddr)
		err = server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case "worker":
		worker := app.NewWorker(pool, nil, cfg.WorkerInterval, nil)
		worker.ConfigureRazorpay(cfg.Razorpay)
		worker.ConfigureOperationalRetention(cfg.RazorpayRawPayloadRetention)
		if _, err := startMetricsServer(ctx, cfg.MetricsAddr, worker.MetricsHandler()); err != nil {
			return err
		}
		return worker.Run(ctx)
	default:
		return fmt.Errorf("unknown command %q", os.Args[1])
	}
}

func startMetricsServer(ctx context.Context, addr string, handler http.Handler) (*http.Server, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen for metrics: %w", err)
	}
	server := &http.Server{
		Addr: addr, Handler: handler, ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
		MaxHeaderBytes: 8 << 10,
	}
	go func() {
		<-ctx.Done()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownContext)
	}()
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Error("metrics server stopped", "error", serveErr)
		}
	}()
	return server, nil
}

func loadEnvironment(filenames ...string) error {
	if err := godotenv.Load(filenames...); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("load .env: %w", err)
	}
	return nil
}

func validateAPIAuthConfig(cfg config.Config) error {
	if cfg.DelegationIssuer == "" || cfg.DelegationAudience == "" || cfg.DelegationDiscoveryURL == "" {
		return errors.New("DELEGATION_ISSUER, DELEGATION_AUDIENCE, and DELEGATION_DISCOVERY_URL are required for api")
	}
	for name, value := range map[string]string{
		"DELEGATION_ISSUER":        cfg.DelegationIssuer,
		"DELEGATION_AUDIENCE":      cfg.DelegationAudience,
		"DELEGATION_DISCOVERY_URL": cfg.DelegationDiscoveryURL,
	} {
		parsed, err := url.Parse(value)
		if err != nil || !parsed.IsAbs() || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return fmt.Errorf("%s must be an absolute HTTP(S) URI", name)
		}
	}
	if len(cfg.BFF.Realms) != 2 {
		return errors.New("console and admin BFF configurations are required for api")
	}
	realms := make(map[string]bool, len(cfg.BFF.Realms))
	for _, realm := range cfg.BFF.Realms {
		if err := bff.ValidateConfig(realm); err != nil {
			return fmt.Errorf("invalid %s BFF configuration: %w", realm.Realm, err)
		}
		realms[realm.Realm] = true
	}
	if !realms["console"] || !realms["admin"] {
		return errors.New("console and admin BFF configurations are required for api")
	}
	return nil
}

func newAPIServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

func healthcheck(url string) error {
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck status %d", resp.StatusCode)
	}
	return nil
}
