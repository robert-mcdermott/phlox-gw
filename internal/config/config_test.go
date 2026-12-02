package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadDatabaseConfigDefaultsToSQLite(t *testing.T) {
	clearDatabaseEnv(t)
	dataDir := t.TempDir()

	cfg := loadDatabaseConfig(dataDir)

	if cfg.Driver != "sqlite" {
		t.Fatalf("driver = %q, want sqlite", cfg.Driver)
	}
	if cfg.Path != filepath.Join(dataDir, "phlox-gw.db") {
		t.Fatalf("path = %q, want default sqlite path", cfg.Path)
	}
	if cfg.URL != "" {
		t.Fatalf("url = %q, want empty", cfg.URL)
	}
}

func TestLoadDatabaseConfigInfersPostgresFromURL(t *testing.T) {
	clearDatabaseEnv(t)
	t.Setenv("PHLOX_GW_DATABASE_URL", "postgres://phlox:secret@localhost:5432/phlox_gw?sslmode=disable")

	cfg := loadDatabaseConfig(t.TempDir())

	if cfg.Driver != "postgres" {
		t.Fatalf("driver = %q, want postgres", cfg.Driver)
	}
	if cfg.URL == "" {
		t.Fatal("expected database URL")
	}
	if err := validateDatabaseConfig(cfg); err != nil {
		t.Fatalf("validateDatabaseConfig returned error: %v", err)
	}
}

func TestLoadDeploymentConfigDefaultsFromDatabaseDriver(t *testing.T) {
	clearDeploymentEnv(t)

	sqlite := loadDeploymentConfig(DatabaseConfig{Driver: "sqlite"})
	if sqlite.Mode != "single-sqlite" {
		t.Fatalf("sqlite mode = %q, want single-sqlite", sqlite.Mode)
	}
	if sqlite.InstanceID == "" {
		t.Fatal("expected derived instance id")
	}

	postgres := loadDeploymentConfig(DatabaseConfig{Driver: "postgres"})
	if postgres.Mode != "single-postgres" {
		t.Fatalf("postgres mode = %q, want single-postgres", postgres.Mode)
	}
}

func TestValidateClusterDeploymentRequiresPostgresAndSessionSecret(t *testing.T) {
	deployment := DeploymentConfig{
		Mode:              "cluster-postgres",
		InstanceID:        "node-1",
		HeartbeatInterval: time.Second,
		NodeStaleAfter:    3 * time.Second,
	}
	if err := validateDeploymentConfig(deployment, DatabaseConfig{Driver: "sqlite"}, false); err == nil || !strings.Contains(err.Error(), "cluster-postgres requires") {
		t.Fatalf("expected postgres requirement error, got %v", err)
	}
	if err := validateDeploymentConfig(deployment, DatabaseConfig{Driver: "postgres"}, true); err == nil || !strings.Contains(err.Error(), "PHLOX_GW_SESSION_SECRET") {
		t.Fatalf("expected session secret requirement error, got %v", err)
	}
	if err := validateDeploymentConfig(deployment, DatabaseConfig{Driver: "postgres"}, false); err != nil {
		t.Fatalf("validateDeploymentConfig returned error: %v", err)
	}
}

func clearDatabaseEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"PHLOX_GW_DATABASE_URL",
		"PHLOX_GW_POSTGRES_DSN",
		"PHLOX_GW_DATABASE_DRIVER",
		"PHLOX_GW_DB_DRIVER",
		"PHLOX_GW_DB_PATH",
		"PHLOX_GW_DB_MAX_OPEN_CONNS",
		"PHLOX_GW_DB_MAX_IDLE_CONNS",
		"PHLOX_GW_DB_CONN_MAX_LIFETIME",
		"PHLOX_GW_DB_MIGRATION_LOCK_TIMEOUT",
	} {
		t.Setenv(key, "")
	}
}

func clearDeploymentEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"PHLOX_GW_DEPLOYMENT_MODE",
		"PHLOX_GW_INSTANCE_ID",
		"PHLOX_GW_CLUSTER_HEARTBEAT_INTERVAL",
		"PHLOX_GW_CLUSTER_NODE_STALE_AFTER",
	} {
		t.Setenv(key, "")
	}
}

func TestParseTrustedProxies(t *testing.T) {
	prefixes, err := ParseTrustedProxies([]string{"127.0.0.1", "10.1.2.3/8", "::1", "2001:db8::/32", "::ffff:192.168.0.0/112", " "})
	if err != nil {
		t.Fatalf("ParseTrustedProxies returned error: %v", err)
	}
	want := []string{"127.0.0.1/32", "10.0.0.0/8", "::1/128", "2001:db8::/32", "192.168.0.0/16"}
	if len(prefixes) != len(want) {
		t.Fatalf("got %d prefixes, want %d: %v", len(prefixes), len(want), prefixes)
	}
	for i, prefix := range prefixes {
		if prefix.String() != want[i] {
			t.Fatalf("prefix %d = %q, want %q", i, prefix, want[i])
		}
	}
}

func TestParseTrustedProxiesRejectsInvalidEntries(t *testing.T) {
	for _, value := range []string{"proxy.example.com", "10.0.0.0/33", "300.1.1.1", "::ffff:10.0.0.0/64"} {
		if _, err := ParseTrustedProxies([]string{value}); err == nil {
			t.Fatalf("ParseTrustedProxies(%q) returned no error", value)
		} else if !strings.Contains(err.Error(), "PHLOX_GW_TRUSTED_PROXIES") {
			t.Fatalf("error %q does not name the setting", err)
		}
	}
}

func TestParseTrustedProxiesEmptyTrustsNothing(t *testing.T) {
	prefixes, err := ParseTrustedProxies(nil)
	if err != nil {
		t.Fatalf("ParseTrustedProxies returned error: %v", err)
	}
	if len(prefixes) != 0 {
		t.Fatalf("got %v, want no trusted proxies", prefixes)
	}
}

func TestShutdownTimeout(t *testing.T) {
	t.Setenv("PHLOX_GW_SHUTDOWN_TIMEOUT", "")
	if got := shutdownTimeout(); got != 10*time.Second {
		t.Fatalf("default = %v, want 10s", got)
	}
	t.Setenv("PHLOX_GW_SHUTDOWN_TIMEOUT", "45s")
	if got := shutdownTimeout(); got != 45*time.Second {
		t.Fatalf("configured = %v, want 45s", got)
	}
	for _, bad := range []string{"0s", "-5s", "soon"} {
		t.Setenv("PHLOX_GW_SHUTDOWN_TIMEOUT", bad)
		if got := shutdownTimeout(); got != 10*time.Second {
			t.Fatalf("%q = %v, want the 10s default", bad, got)
		}
	}
}
