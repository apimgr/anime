package config

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestConfigurationEventIgnoresChmodOnlyEvents(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "server.yml")
	for _, test := range []struct {
		name string
		op   fsnotify.Op
		want bool
	}{
		{name: "chmod", op: fsnotify.Chmod, want: false},
		{name: "write", op: fsnotify.Write, want: true},
		{name: "chmod with write", op: fsnotify.Chmod | fsnotify.Write, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := configurationEvent(configPath, fsnotify.Event{Name: configPath, Op: test.op}); got != test.want {
				t.Fatalf("configurationEvent() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestReadRetainedYAMLMapKeepsLastGoodFileUntilRemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  mode: production\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first, ok := readRetainedYAMLMap(path)
	if !ok || first["server"] == nil {
		t.Fatal("valid config was not read and cached")
	}
	if err := os.WriteFile(path, []byte("server: [unterminated\n"), 0600); err != nil {
		t.Fatal(err)
	}
	retained, ok := readRetainedYAMLMap(path)
	if !ok || retained["server"] == nil {
		t.Fatal("unparseable config did not retain its last good copy")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := readRetainedYAMLMap(path); ok {
		t.Fatal("removed config file remained active")
	}
}

func TestWatcherObservesConfigDropinAndAssets(t *testing.T) {
	root := t.TempDir()
	dropins := filepath.Join(root, "server.d")
	assets := filepath.Join(root, "assets", "brand")
	if err := os.MkdirAll(dropins, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(assets, 0700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "server.yml")
	if err := os.WriteFile(configPath, []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	changed := make(chan struct{}, 4)
	watcher, err := Watch(configPath, func() { changed <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = watcher.Close() }()
	for _, path := range []string{filepath.Join(dropins, "10-test.yml"), filepath.Join(assets, "logo.svg")} {
		if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-changed:
		case <-time.After(5 * time.Second):
			t.Fatalf("watcher did not report change to %s", filepath.Base(path))
		}
	}
}

func TestWatcherCloseWaitsForInFlightCallback(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "server.yml")
	if err := os.WriteFile(configPath, []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var callbackOnce sync.Once
	watcher, err := Watch(configPath, func() {
		callbackOnce.Do(func() {
			close(started)
			<-release
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte("server:\n  mode: production\n"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher callback did not start")
	}
	closed := make(chan struct{})
	go func() {
		_ = watcher.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("watcher closed before its in-flight callback finished")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher close did not complete after its callback finished")
	}
}
