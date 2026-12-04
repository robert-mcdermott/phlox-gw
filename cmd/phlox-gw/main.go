package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	phloxgw "github.com/robert-mcdermott/phlox-gw"
	"github.com/robert-mcdermott/phlox-gw/internal/auth"
	"github.com/robert-mcdermott/phlox-gw/internal/clienthelper"
	"github.com/robert-mcdermott/phlox-gw/internal/config"
	"github.com/robert-mcdermott/phlox-gw/internal/httpapi"
	"github.com/robert-mcdermott/phlox-gw/internal/secrets"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
	"github.com/robert-mcdermott/phlox-gw/internal/telemetry"
)

func main() {
	if printVersion(os.Args[1:], os.Stdout) {
		return
	}
	// "phlox-gw client ..." configures coding agents on this machine to use a
	// gateway. It does not start one and reads none of the server's settings.
	if len(os.Args) > 1 && os.Args[1] == "client" {
		rt, err := clienthelper.NewRuntime()
		if err != nil {
			fmt.Fprintln(os.Stderr, "phlox-gw client:", err)
			os.Exit(1)
		}
		os.Exit(clienthelper.Main(os.Args[2:], rt))
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("load config", "error", err)
		os.Exit(1)
	}
	applyBuildDefaults(&cfg)

	db, err := store.OpenWithOptions(store.OpenOptions{
		Driver:               cfg.Database.Driver,
		Path:                 cfg.Database.Path,
		URL:                  cfg.Database.URL,
		MaxOpenConns:         cfg.Database.MaxOpenConns,
		MaxIdleConns:         cfg.Database.MaxIdleConns,
		ConnMaxLifetime:      cfg.Database.ConnMaxLifetime,
		MigrationLockTimeout: cfg.Database.MigrationLockTimeout,
	})
	if err != nil {
		logger.Error("open database", "driver", cfg.Database.Driver, "target", databaseLogTarget(cfg), "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := protectProviderSecrets(db, cfg, logger); err != nil {
		logger.Error("protect stored provider credentials", "error", err)
		os.Exit(1)
	}

	temporaryPassword, err := auth.NewTemporaryPassword()
	if err != nil {
		logger.Error("generate temporary administrator password", "error", err)
		os.Exit(1)
	}
	adminHash, err := auth.HashPassword(temporaryPassword)
	if err != nil {
		logger.Error("hash seed password", "error", err)
		os.Exit(1)
	}
	seedResult, err := db.EnsureBootstrapData(adminHash)
	if err != nil {
		logger.Error("seed database", "error", err)
		os.Exit(1)
	}
	bootstrapPassword := ""
	if seedResult.AdminCreated {
		bootstrapPassword = temporaryPassword
	}
	printStartupBanner(os.Stdout, newStartupBanner(cfg, bootstrapPassword), terminalColorsEnabled(os.Stdout))

	tel, err := telemetry.New(context.Background(), cfg.Telemetry, logger)
	if err != nil {
		logger.Error("initialize telemetry", "error", err)
		os.Exit(1)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tel.Shutdown(ctx); err != nil {
			logger.Warn("telemetry shutdown failed", "error", err)
		}
	}()

	handler, err := httpapi.New(httpapi.Options{
		Config:     cfg,
		Store:      db,
		Frontend:   phloxgw.Frontend,
		Logger:     logger,
		HTTPClient: &http.Client{Timeout: 10 * time.Minute},
		Telemetry:  tel,
	})
	if err != nil {
		logger.Error("initialize api", "error", err)
		os.Exit(1)
	}

	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("phlox-gw listening", "version", phloxgw.Version(), "commit", valueOrUnknown(phloxgw.BuildCommit), "addr", cfg.Addr, "deployment_mode", cfg.Deployment.Mode, "instance_id", cfg.Deployment.InstanceID, "db_driver", cfg.Database.Driver, "db", databaseLogTarget(cfg))
		if cfg.UsingDefaultSecret {
			logger.Warn("using development session secret; set PHLOX_GW_SESSION_SECRET before shared use")
		}
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server failed", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	shutdownTimeout := cfg.ShutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = 10 * time.Second
	}
	logger.Info("shutting down", "timeout", shutdownTimeout.String())
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		logger.Error("shutdown failed", "error", err)
		os.Exit(1)
	}
	if err := db.DeleteClusterNode(context.Background(), cfg.Deployment.InstanceID); err != nil && !errors.Is(err, store.ErrNotFound) {
		logger.Warn("release cluster node registration failed", "instance_id", cfg.Deployment.InstanceID, "error", err)
	}
}

func printVersion(args []string, w io.Writer) bool {
	if len(args) != 1 || args[0] != "--version" {
		return false
	}
	_, _ = fmt.Fprintln(w, phloxgw.VersionString())
	return true
}

func applyBuildDefaults(cfg *config.Config) {
	if cfg.Telemetry.ServiceVersion == "" {
		cfg.Telemetry.ServiceVersion = phloxgw.Version()
	}
}

func valueOrUnknown(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "unknown"
	}
	return value
}

func databaseLogTarget(cfg config.Config) string {
	if cfg.Database.Driver == "postgres" {
		return "postgres"
	}
	return cfg.DBPath
}

// protectProviderSecrets loads the secrets key and brings every stored
// provider credential under it before the gateway serves traffic.
func protectProviderSecrets(db *store.Store, cfg config.Config, logger *slog.Logger) error {
	box, source, err := secrets.Resolve(secrets.Options{
		Key:          cfg.Secrets.Key,
		KeyFile:      cfg.Secrets.KeyFile,
		PreviousKeys: cfg.Secrets.PreviousKeys,
		// Nodes sharing one database must share one key, so a cluster node
		// never generates its own.
		AllowCreate: cfg.Deployment.Mode != "cluster-postgres",
	})
	if err != nil {
		return err
	}
	db.SetSecretBox(box)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	result, err := db.ProtectStoredSecrets(ctx, cfg.Secrets.DiscardUnreadable)
	if err != nil {
		return fmt.Errorf("%w; restore the original key with PHLOX_GW_SECRETS_KEY or PHLOX_GW_SECRETS_KEY_FILE, add it to PHLOX_GW_SECRETS_KEY_PREVIOUS if the key was rotated, or set PHLOX_GW_SECRETS_DISCARD_UNREADABLE=true to clear the unreadable credentials and enter them again", err)
	}
	logger.Info("provider credential encryption enabled", "key_id", box.CurrentKeyID(), "key_source", source.Kind, "encrypted", result.Encrypted, "rekeyed", result.Rekeyed)
	if source.Kind == "generated" {
		logger.Warn("generated a new secrets key file; back it up separately from the database, because stored provider credentials cannot be read without it", "path", source.KeyFile)
	}
	for _, item := range result.Discarded {
		logger.Warn("cleared a stored provider credential that could not be decrypted; enter it again in Admin -> Providers", "credential", item)
	}
	if cfg.Secrets.DiscardUnreadable {
		logger.Warn("PHLOX_GW_SECRETS_DISCARD_UNREADABLE is set; remove it once provider credentials have been re-entered")
	}
	return nil
}
