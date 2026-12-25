package runtime

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/database"
	"github.com/apimgr/anime/src/updater"
)

type persistedUpdateStatus struct {
	State      string
	Channel    string
	CheckedAt  time.Time
	HasCheck   bool
	TaskFailed bool
	TaskStatus string
}

func recordUpdateCheck(ctx context.Context, db *sql.DB, channel, currentVersion string, release *updater.Release, checkedAt time.Time) error {
	latestVersion := currentVersion
	available := false
	if release != nil {
		latestVersion = release.TagName
		available = true
	}
	_, err := db.ExecContext(ctx, `INSERT INTO update_check_state (id, channel, current_version, latest_version, available, checked_at) VALUES ('server', ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET channel=excluded.channel, current_version=excluded.current_version, latest_version=excluded.latest_version, available=excluded.available, checked_at=excluded.checked_at`, channel, currentVersion, latestVersion, available, checkedAt.UTC().Unix())
	return err
}

func persistUpdateCheck(cfg *config.Config, release *updater.Release) error {
	if cfg == nil || strings.TrimSpace(cfg.DataDir) == "" {
		return errors.New("update status data directory is required")
	}
	db, err := database.Open(cfg.Server.Database, filepath.Join(cfg.DataDir, "db"))
	if err != nil {
		return err
	}
	defer func() { _ = db.SQL.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return recordUpdateCheck(ctx, db.SQL, cfg.Server.Update.Branch, Version, release, time.Now().UTC())
}

func readPersistedUpdateStatus(cfg *config.Config, dataDir, currentVersion string) persistedUpdateStatus {
	result := persistedUpdateStatus{State: "unknown"}
	if cfg == nil {
		return result
	}
	databaseConfig := cfg.Server.Database
	if strings.EqualFold(strings.TrimSpace(databaseConfig.Driver), "sqlite") || strings.TrimSpace(databaseConfig.Driver) == "" {
		path := strings.TrimSpace(os.ExpandEnv(databaseConfig.URL))
		if path == "" {
			path = filepath.Join(dataDir, "db", "server.db")
		}
		if _, err := os.Stat(path); err != nil {
			return result
		}
	}
	db, err := database.Open(databaseConfig, filepath.Join(dataDir, "db"))
	if err != nil {
		return result
	}
	defer func() { _ = db.SQL.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var channel, checkedVersion, latestVersion string
	var available bool
	var checkedAt int64
	err = db.SQL.QueryRowContext(ctx, `SELECT channel, current_version, latest_version, available, checked_at FROM update_check_state WHERE id = 'server'`).Scan(&channel, &checkedVersion, &latestVersion, &available, &checkedAt)
	if err != nil {
		return result
	}
	result.HasCheck = true
	result.Channel = channel
	result.CheckedAt = time.Unix(checkedAt, 0).UTC()
	age := time.Since(result.CheckedAt)
	if age >= 0 && age <= 48*time.Hour && checkedVersion == currentVersion {
		result.State = "current"
		if available && latestVersion != checkedVersion {
			result.State = "available"
		}
	}
	var lastTaskStatus string
	err = db.SQL.QueryRowContext(ctx, `SELECT status FROM scheduler_history WHERE task_id = 'update_check' ORDER BY started_at DESC, id DESC LIMIT 1`).Scan(&lastTaskStatus)
	if err == nil && lastTaskStatus == "failed" {
		result.TaskFailed = true
		result.TaskStatus = lastTaskStatus
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		result.TaskFailed = false
	}
	return result
}
