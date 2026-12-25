package runtime

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/database"
	"github.com/apimgr/anime/src/updater"
)

func TestPersistedUpdateStatusFreshStaleAndTaskFailure(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.DataDir = dataDir
	db, err := database.Open(cfg.Server.Database, filepath.Join(dataDir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.SQL.Close() }()
	checkedAt := time.Now().UTC().Add(-time.Hour)
	if err := recordUpdateCheck(context.Background(), db.SQL, "stable", "1.0.0", &updater.Release{TagName: "1.1.0"}, checkedAt); err != nil {
		t.Fatalf("recordUpdateCheck() error = %v", err)
	}
	if _, err := db.SQL.Exec(`INSERT INTO scheduler_history (task_id, started_at, finished_at, status) VALUES ('update_check', ?, ?, 'failed')`, checkedAt.Unix()+10, checkedAt.Unix()+11); err != nil {
		t.Fatal(err)
	}
	status := readPersistedUpdateStatus(cfg, dataDir, "1.0.0")
	if status.State != "available" || status.Channel != "stable" || !status.TaskFailed || !status.HasCheck {
		t.Fatalf("fresh update status = %+v", status)
	}
	if stale := readPersistedUpdateStatus(cfg, dataDir, "0.9.0"); stale.State != "unknown" || !stale.HasCheck {
		t.Fatalf("version-mismatched update status = %+v", stale)
	}
	if err := recordUpdateCheck(context.Background(), db.SQL, "stable", "1.0.0", nil, time.Now().UTC().Add(-49*time.Hour)); err != nil {
		t.Fatalf("record stale check: %v", err)
	}
	if stale := readPersistedUpdateStatus(cfg, dataDir, "1.0.0"); stale.State != "unknown" || !stale.HasCheck {
		t.Fatalf("old update status = %+v", stale)
	}
}
