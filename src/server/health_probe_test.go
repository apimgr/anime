package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/apimgr/anime/src/config"
)

func TestHealthStatusPrecedence(t *testing.T) {
	base := coreHealthChecks{database: "ok", cache: "ok", disk: "ok", scheduler: "ok", criticalHealthy: true}
	tests := []struct {
		name   string
		checks coreHealthChecks
		status string
		code   int
	}{
		{name: "healthy", checks: base, status: "healthy", code: 200},
		{name: "restart required", checks: func() coreHealthChecks { checks := base; checks.pendingRestart = true; return checks }(), status: "restart_required", code: 200},
		{name: "degraded takes precedence over restart", checks: func() coreHealthChecks {
			checks := base
			checks.pendingRestart = true
			checks.cache = "error"
			return checks
		}(), status: "degraded", code: 200},
		{name: "degraded reason sets status", checks: func() coreHealthChecks {
			checks := base
			checks.degradedReasons = []string{"server_token_invalid"}
			return checks
		}(), status: "degraded", code: 200},
		{name: "unhealthy takes precedence over restart", checks: func() coreHealthChecks {
			checks := base
			checks.pendingRestart = true
			checks.database = "error"
			return checks
		}(), status: "unhealthy", code: 503},
		{name: "maintenance takes precedence over unhealthy", checks: func() coreHealthChecks {
			checks := base
			checks.maintenance = true
			checks.database = "error"
			return checks
		}(), status: "maintenance", code: 503},
		{name: "shutdown takes precedence", checks: func() coreHealthChecks {
			checks := base
			checks.shuttingDown = true
			checks.database = "error"
			return checks
		}(), status: "shutting_down", code: 503},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			status, code := healthStatusFromSnapshot(test.checks)
			if status != test.status || code != test.code {
				t.Fatalf("healthStatusFromSnapshot() = %q, %d; want %q, %d", status, code, test.status, test.code)
			}
		})
	}
}

func TestRemoveExpiredTempFilesIsScopedAndSkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	oldOwned := filepath.Join(root, "anime-old.tmp")
	oldOther := filepath.Join(root, "other-old.tmp")
	if err := os.WriteFile(oldOwned, []byte("owned"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldOther, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(oldOwned, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(oldOther, old, old); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "anime-link")
	if err := os.Symlink(oldOther, link); err != nil {
		t.Fatal(err)
	}
	if err := removeExpiredTempFiles(root, 24*time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(oldOwned); !os.IsNotExist(err) {
		t.Fatalf("expired owned file remains: %v", err)
	}
	if _, err := os.Stat(oldOther); err != nil {
		t.Fatalf("non-owned file was removed: %v", err)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("symlink was removed: %v", err)
	}
}

func TestRemoveExpiredRegularFilesKeepsRecentAndNonRegularEntries(t *testing.T) {
	root := t.TempDir()
	oldPath := filepath.Join(root, "old.log")
	recentPath := filepath.Join(root, "recent.log")
	if err := os.WriteFile(oldPath, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recentPath, []byte("recent"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(oldPath, old, old); err != nil {
		t.Fatal(err)
	}
	if err := removeExpiredRegularFiles(root, 24*time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expired log remains: %v", err)
	}
	if _, err := os.Stat(recentPath); err != nil {
		t.Fatalf("recent log was removed: %v", err)
	}
}

func TestPersistedMaintenanceStateRestoresAndClearsOnRecovery(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), ".maintenance-state.json")
	since := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	server := &Server{cfg: config.DefaultConfig(), maintenanceStatePath: statePath}
	state := healthMaintenance{Reason: "database_connection", Since: since}
	if err := server.persistMaintenanceState(state); err != nil {
		t.Fatal(err)
	}
	restarted := &Server{cfg: config.DefaultConfig(), maintenanceStatePath: statePath}
	restarted.restoreMaintenanceState()
	if !restarted.maintenance.Load() || !restarted.maintenanceRestarted || restarted.maintenanceInfo.Reason != "database_connection" || !restarted.maintenanceInfo.Since.Equal(since) {
		t.Fatalf("restored maintenance state = %#v", restarted.maintenanceInfo)
	}
	restarted.updateMaintenanceState(since.Add(time.Minute), "ok", "ok")
	if restarted.maintenance.Load() {
		t.Fatal("maintenance remained active after recovery")
	}
	if _, err := os.Lstat(statePath); !os.IsNotExist(err) {
		t.Fatalf("persisted maintenance state remains after recovery: %v", err)
	}
}

func TestMaintenanceStatePreservesPublicRetryDetails(t *testing.T) {
	server := &Server{}
	since := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	last := since.Add(time.Minute)
	next := last.Add(30 * time.Second)
	server.SetMaintenanceDetails("database_connection", since, healthSelfHealing{Enabled: true, Attempts: 2, LastAttempt: &last, NextAttempt: &next})
	checks := server.cachedCoreHealth()
	if !checks.maintenance || checks.maintenanceInfo.Reason != "database_connection" || !checks.maintenanceInfo.Since.Equal(since) {
		t.Fatalf("maintenance state = %#v", checks.maintenanceInfo)
	}
	if checks.maintenanceInfo.SelfHealing.Attempts != 2 || checks.maintenanceInfo.SelfHealing.LastAttempt == nil || !checks.maintenanceInfo.SelfHealing.LastAttempt.Equal(last) || checks.maintenanceInfo.SelfHealing.NextAttempt == nil || !checks.maintenanceInfo.SelfHealing.NextAttempt.Equal(next) {
		t.Fatalf("self-healing state = %#v", checks.maintenanceInfo.SelfHealing)
	}
	server.SetDegradedReasons([]string{"server_token_invalid", "server_token_invalid", "unsafe_path"})
	checks = server.cachedCoreHealth()
	if len(checks.degradedReasons) != 1 || checks.degradedReasons[0] != "server_token_invalid" {
		t.Fatalf("degraded reasons = %#v", checks.degradedReasons)
	}
}

func TestMaintenanceSelfHealingRetriesAndExhausts(t *testing.T) {
	server := &Server{cfg: config.DefaultConfig()}
	server.cfg.Server.Maintenance.SelfHealing.RetryInterval = "1s"
	server.cfg.Server.Maintenance.SelfHealing.MaxAttempts = 2
	started := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	server.updateMaintenanceState(started, "error", "ok")
	first := server.cachedCoreHealth().maintenanceInfo
	if !first.SelfHealing.Enabled || first.SelfHealing.Attempts != 0 || first.SelfHealing.NextAttempt == nil || !first.SelfHealing.NextAttempt.Equal(started.Add(time.Second)) {
		t.Fatalf("initial maintenance retry state = %#v", first)
	}
	server.updateMaintenanceState(started.Add(time.Second), "error", "ok")
	second := server.cachedCoreHealth().maintenanceInfo
	if second.SelfHealing.Attempts != 1 || second.SelfHealing.LastAttempt == nil {
		t.Fatalf("first maintenance attempt state = %#v", second)
	}
	server.updateMaintenanceState(started.Add(2*time.Second), "error", "ok")
	last := server.cachedCoreHealth().maintenanceInfo
	if !last.SelfHealing.Exhausted || last.SelfHealing.Enabled || last.SelfHealing.NextAttempt != nil || last.SelfHealing.Attempts != 2 {
		t.Fatalf("exhausted maintenance state = %#v", last)
	}
	server.updateMaintenanceState(started.Add(3*time.Second), "ok", "ok")
	if server.maintenance.Load() {
		t.Fatal("maintenance stayed enabled after health recovered")
	}
}

func TestServerHealthStateSignals(t *testing.T) {
	server := &Server{}
	server.SetRestartRequired([]string{"server.port"})
	checks := server.cachedCoreHealth()
	if !checks.pendingRestart || len(checks.restartReasons) != 1 || checks.restartReasons[0] != "server.port" {
		t.Fatalf("restart state = %#v, want one pending restart reason", checks)
	}
	status, code := healthStatusFromSnapshot(checks)
	if status != "unhealthy" || code != 503 {
		t.Fatalf("unhealthy component did not take precedence over restart: %q, %d", status, code)
	}
	server.SetMaintenance(true)
	checks = server.cachedCoreHealth()
	status, code = healthStatusFromSnapshot(checks)
	if status != "maintenance" || code != 503 {
		t.Fatalf("maintenance status = %q, %d; want maintenance, 503", status, code)
	}
	server.SetShuttingDown()
	checks = server.cachedCoreHealth()
	status, code = healthStatusFromSnapshot(checks)
	if status != "shutting_down" || code != 503 {
		t.Fatalf("shutdown status = %q, %d; want shutting_down, 503", status, code)
	}
}
