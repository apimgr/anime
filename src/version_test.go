package main

import "testing"

func TestBuildEpochAndDate(t *testing.T) {
	previousEpoch, previousDate := BuildEpoch, BuildDate
	t.Cleanup(func() {
		BuildEpoch, BuildDate = previousEpoch, previousDate
	})
	BuildEpoch = "invalid"
	if got := buildEpoch(); got != 0 {
		t.Fatalf("buildEpoch() = %d, want 0 for invalid metadata", got)
	}
	setBuildDate()
	if BuildDate != "N/A" {
		t.Fatalf("BuildDate = %q, want N/A for invalid metadata", BuildDate)
	}
	BuildEpoch = "1765112713"
	if got := buildEpoch(); got != 1765112713 {
		t.Fatalf("buildEpoch() = %d, want 1765112713", got)
	}
	setBuildDate()
	if BuildDate != "2025-12-07T13:05:13Z" {
		t.Fatalf("BuildDate = %q, want RFC 3339 UTC output", BuildDate)
	}
}
