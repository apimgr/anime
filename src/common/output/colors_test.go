package output

import "testing"

func TestColorEnabledPriority(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TERM", "dumb")
	if ColorEnabled(nil) {
		t.Fatal("auto color must be disabled by NO_COLOR")
	}
	force := true
	if !ColorEnabled(&force) {
		t.Fatal("explicit color enable must override NO_COLOR and TERM=dumb")
	}
	force = false
	if ColorEnabled(&force) {
		t.Fatal("explicit color disable must remain disabled")
	}
}

func TestEmojiEnabled(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	if !EmojiEnabled() {
		t.Fatal("emoji output should be enabled by default")
	}
	t.Setenv("NO_COLOR", "1")
	if EmojiEnabled() {
		t.Fatal("NO_COLOR must disable emoji output")
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	if EmojiEnabled() {
		t.Fatal("TERM=dumb must disable emoji output")
	}
}
