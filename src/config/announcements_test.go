package config

import (
	"strings"
	"testing"
)

func TestValidateAnnouncementsSkipsInvalidAndDuplicateIDs(t *testing.T) {
	validated := validateAnnouncements([]AnnouncementConfig{
		{ID: "maintenance-1", Message: "Scheduled maintenance"},
		{ID: "maintenance-1", Message: "Duplicate maintenance"},
		{ID: "Invalid_ID", Message: "Malformed id"},
		{ID: "missing-message"},
		{ID: "bad-window", Message: "Invalid window", Start: "not-a-date"},
		{ID: "unknown-type", Type: "critical", Message: "Type defaults safely"},
	})
	if len(validated) != 2 {
		t.Fatalf("validated %d announcements, want 2: %+v", len(validated), validated)
	}
	if validated[0].ID != "maintenance-1" || validated[0].Type != "info" {
		t.Fatalf("default announcement type was not applied: %+v", validated[0])
	}
	if validated[1].ID != "unknown-type" || validated[1].Type != "info" {
		t.Fatalf("invalid announcement type did not use info: %+v", validated[1])
	}
}

func TestValidAnnouncementIDMatchesConfigContract(t *testing.T) {
	for _, value := range []string{"a", "0", "maintenance-2026-12", strings.Repeat("a", 64)} {
		if !validAnnouncementID(value) {
			t.Errorf("valid announcement ID %q was rejected", value)
		}
	}
	for _, value := range []string{"", "-leading", "Uppercase", "bad_id", "bad.id", "has space", strings.Repeat("a", 65)} {
		if validAnnouncementID(value) {
			t.Errorf("invalid announcement ID %q was accepted", value)
		}
	}
}
