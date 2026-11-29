package instance

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCheckPIDFileRecognizesCurrentExecutable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "anime.pid")
	if err := WritePIDFile(path, os.Getpid()); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	running, pid, err := CheckPIDFile(path, executable)
	if err != nil {
		t.Fatal(err)
	}
	if !running || pid != os.Getpid() {
		t.Fatalf("CheckPIDFile() = (%t, %d), want (true, %d)", running, pid, os.Getpid())
	}
}

func TestCheckPIDFileRemovesCorruptAndReusedPIDFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "anime.pid")
	for _, content := range []string{"not-a-pid", "0", "-5"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		running, pid, err := CheckPIDFile(path, "anime")
		if err != nil || running || pid != 0 {
			t.Fatalf("CheckPIDFile(%q) = (%t, %d, %v), want (false, 0, nil)", content, running, pid, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("invalid PID file %q was not removed: %v", content, err)
		}
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	running, pid, err := CheckPIDFile(path, "different-binary")
	if err != nil || running || pid != 0 {
		t.Fatalf("reused PID result = (%t, %d, %v), want (false, 0, nil)", running, pid, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PID file for another executable was not removed: %v", err)
	}
}

func TestCheckPIDFileRemovesStalePID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "anime.pid")
	if err := os.WriteFile(path, []byte("2147483647"), 0600); err != nil {
		t.Fatal(err)
	}
	running, pid, err := CheckPIDFile(path, "anime")
	if err != nil || running || pid != 0 {
		t.Fatalf("stale PID result = (%t, %d, %v), want (false, 0, nil)", running, pid, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stale PID file was not removed: %v", err)
	}
}

func TestWritePIDFileDoesNotOverwriteAndRemoveOnlyOwnPID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "anime.pid")
	if err := WritePIDFile(path, 12345); err != nil {
		t.Fatal(err)
	}
	if err := WritePIDFile(path, 12346); err == nil {
		t.Fatal("WritePIDFile unexpectedly replaced an existing PID file")
	}
	if err := RemovePIDFile(path, 12346); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(contents)) != "12345" {
		t.Fatalf("PID file changed after mismatched removal: %q", contents)
	}
	if err := RemovePIDFile(path, 12345); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PID file was not removed: %v", err)
	}
}
