package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func datasetHealth(directory, filename string, jsonArray bool) string {
	data, err := os.ReadFile(filepath.Join(directory, filename))
	if err != nil || len(data) == 0 {
		return "error"
	}
	if jsonArray {
		var records []json.RawMessage
		if json.Unmarshal(data, &records) != nil || len(records) == 0 {
			return "error"
		}
	}
	if filename == "trivy.db" {
		metadata, err := os.ReadFile(filepath.Join(directory, "metadata.json"))
		if err != nil {
			return "error"
		}
		var value struct {
			NextUpdate time.Time `json:"NextUpdate"`
		}
		if json.Unmarshal(metadata, &value) != nil || value.NextUpdate.IsZero() {
			return "error"
		}
	}
	stamp, err := os.ReadFile(filepath.Join(directory, ".last_updated"))
	if err != nil {
		return "error"
	}
	updated, err := time.Parse(time.RFC3339, strings.TrimSpace(string(stamp)))
	if err != nil {
		return "error"
	}
	if time.Since(updated) > 72*time.Hour {
		return "degraded"
	}
	return "ok"
}
