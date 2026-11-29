//go:build !windows

package privilege

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestServiceAccountMarkerRoundTripAndValidation(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("service account provenance is root-owned")
	}
	parent := t.TempDir()
	dataDir := filepath.Join(parent, "data")
	if err := prepareAccountMarkerParent(dataDir); err != nil {
		t.Fatal(err)
	}
	if err := writeServiceAccountMarker(dataDir, 456, 456); err != nil {
		t.Fatal(err)
	}
	marker, err := readServiceAccountMarker(dataDir)
	if err != nil || marker.UID != 456 || marker.GID != 456 {
		t.Fatalf("service marker = %#v, %v", marker, err)
	}
	path := serviceAccountMarkerPath(dataDir)
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("marker permissions = %v, %v", info, err)
	}
	if ServiceAccountWasCreated(dataDir) {
		t.Fatal("a marker alone proved account creation without matching the live anime user")
	}
	if err := RemoveServiceAccount(filepath.Join(parent, "missing")); err != nil {
		t.Fatalf("missing marker removal should be a no-op: %v", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readServiceAccountMarker(dataDir); err == nil {
		t.Fatal("insecure service marker permissions were accepted")
	}
	if err := os.WriteFile(path, []byte("not json"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readServiceAccountMarker(dataDir); err == nil {
		t.Fatal("malformed service marker was accepted")
	}
	if _, err := readServiceAccountMarker(filepath.Join(parent, "absent")); err == nil {
		t.Fatal("missing service marker was accepted")
	}
}

func TestServiceAccountPathAndOwnershipHelpers(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	if got := serviceAccountMarkerPath(dataDir); got != filepath.Join(base, ".data.service-account-created") {
		t.Fatalf("marker path = %q", got)
	}
	if _, err := findAvailableID(); err != nil {
		t.Fatalf("find available service UID: %v", err)
	}
	if err := ChownTree("", os.Getuid(), os.Getgid()); err != nil {
		t.Fatalf("empty tree ownership should be a no-op: %v", err)
	}
	if err := ChownTree(filepath.Join(base, "missing"), os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("missing service directory was accepted")
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ChownTree(file, os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("non-directory service path was accepted")
	}
	if err := os.Symlink(base, filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	if err := ChownTree(filepath.Join(base, "link"), os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("symlink service path was accepted")
	}
	if runtime.GOOS == "linux" && serviceUser != "anime" {
		t.Fatalf("unexpected service account name %q", serviceUser)
	}
}

func TestEscalationHelperFormatting(t *testing.T) {
	if got := shellQuote("a'b"); got != `'a'"'"'b'` {
		t.Fatalf("shell quote = %q", got)
	}
	commands := escalationCommands()
	if len(commands) == 0 {
		t.Fatal("no escalation command candidates")
	}
	if !CanEscalate() {
		t.Log("no supported escalation path is available in this test environment")
	}
}

func TestLinuxAccountRemovalCommands(t *testing.T) {
	tests := []struct {
		name      string
		available map[string]bool
		want      [][]string
		wantError bool
	}{
		{
			name:      "shadow tools",
			available: map[string]bool{"userdel": true, "groupdel": true, "deluser": true, "delgroup": true},
			want:      [][]string{{"userdel", serviceUser}, {"groupdel", serviceUser}},
		},
		{
			name:      "BusyBox tools",
			available: map[string]bool{"deluser": true, "delgroup": true},
			want:      [][]string{{"deluser", serviceUser}, {"delgroup", serviceUser}},
		},
		{name: "incomplete tools", available: map[string]bool{"userdel": true}, wantError: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := linuxAccountRemovalCommands(func(name string) (string, error) {
				if test.available[name] {
					return "/sbin/" + name, nil
				}
				return "", exec.ErrNotFound
			})
			if (err != nil) != test.wantError {
				t.Fatalf("linuxAccountRemovalCommands() error = %v, wantError %t", err, test.wantError)
			}
			if !test.wantError && !reflect.DeepEqual(got, test.want) {
				t.Fatalf("linuxAccountRemovalCommands() = %#v, want %#v", got, test.want)
			}
		})
	}
}
