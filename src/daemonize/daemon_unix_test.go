//go:build !windows

package daemonize

import (
	"reflect"
	"testing"
)

func TestFilterDaemonFlag(t *testing.T) {
	input := []string{"--config", "/tmp/config", "--daemon", "--port=8080", "--daemon=true"}
	want := []string{"--config", "/tmp/config", "--port=8080"}
	if got := filterDaemonFlag(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("filterDaemonFlag(%v) = %v, want %v", input, got, want)
	}
}

func TestDaemonEnvironmentReplacesChildMarker(t *testing.T) {
	input := []string{"PATH=/bin", childMarker + "=old", "HOME=/tmp"}
	got := daemonEnvironment(input)
	want := []string{"PATH=/bin", "HOME=/tmp", childMarker + "=1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("daemonEnvironment(%v) = %v, want %v", input, got, want)
	}
}
