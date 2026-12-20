package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Watcher observes the authoritative configuration files and asset directory.
// Directory watches are used so atomic file replacement is observed as well.
type Watcher struct {
	watcher *fsnotify.Watcher
	closed  chan struct{}
	done    chan struct{}
	once    sync.Once
	err     error
}

// Watch starts watching server.yml, server.d, secrets.yml, and assets under the
// configuration directory. Changes are coalesced before onChange is called.
func Watch(configPath string, onChange func()) (*Watcher, error) {
	if onChange == nil {
		return nil, errors.New("configuration watcher callback is required")
	}
	directory := filepath.Dir(configPath)
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("create configuration watcher: %w", err)
	}
	result := &Watcher{watcher: watcher, closed: make(chan struct{}), done: make(chan struct{})}
	if err := watcher.Add(directory); err != nil {
		_ = watcher.Close()
		return nil, fmt.Errorf("watch configuration directory: %w", err)
	}
	result.addChildDirectories(directory)
	go result.run(configPath, onChange)
	return result, nil
}

// Close stops the filesystem watcher and its event loop.
func (w *Watcher) Close() error {
	if w == nil || w.watcher == nil {
		return nil
	}
	w.once.Do(func() {
		close(w.closed)
		w.err = w.watcher.Close()
	})
	<-w.done
	return w.err
}

func (w *Watcher) addChildDirectories(directory string) {
	for _, name := range []string{filepath.Base(configurationDropinDirectory(directory)), "assets"} {
		path := filepath.Join(directory, name)
		info, err := os.Stat(path)
		if err == nil && info.IsDir() {
			add := func(candidate string) {
				if err := w.watcher.Add(candidate); err != nil {
					log.Printf("configuration watcher could not watch %s: %v", name, err)
				}
			}
			add(path)
			if name == "assets" {
				_ = filepath.WalkDir(path, func(candidate string, entry os.DirEntry, walkErr error) error {
					if walkErr != nil {
						return nil
					}
					if candidate != path && entry.IsDir() {
						add(candidate)
					}
					return nil
				})
			}
		}
	}
}

func (w *Watcher) run(configPath string, onChange func()) {
	defer close(w.done)
	var timer *time.Timer
	var timerC <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-w.closed:
			return
		case event, ok := <-w.watcher.Events:
			if !ok {
				return
			}
			if !configurationEvent(configPath, event) {
				continue
			}
			w.addChildDirectories(filepath.Dir(configPath))
			if timer == nil {
				timer = time.NewTimer(150 * time.Millisecond)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(150 * time.Millisecond)
			}
			timerC = timer.C
		case err, ok := <-w.watcher.Errors:
			if !ok {
				return
			}
			log.Printf("configuration watcher error: %v", err)
		case <-timerC:
			timerC = nil
			onChange()
		}
	}
}

func configurationEvent(configPath string, event fsnotify.Event) bool {
	if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
		return false
	}
	name := filepath.Clean(event.Name)
	root := filepath.Clean(filepath.Dir(configPath))
	base := filepath.Base(name)
	dropinDir := configurationDropinDirectory(root)
	dropinName := filepath.Base(dropinDir)
	if name == root {
		return base == dropinName || base == "assets" || base == filepath.Base(configPath) || base == "secrets.yml" || base == "secrets.yaml"
	}
	if filepath.Dir(name) == root {
		return base == filepath.Base(configPath) || base == "secrets.yml" || base == "secrets.yaml" || base == dropinName || base == "assets"
	}
	if filepath.Dir(name) == dropinDir {
		if strings.HasPrefix(base, ".") || strings.HasSuffix(base, ".bak") || strings.HasSuffix(base, "~") || strings.HasSuffix(base, ".orig") {
			return false
		}
		ext := strings.ToLower(filepath.Ext(base))
		return ext == ".yml" || ext == ".yaml"
	}
	assets := filepath.Join(root, "assets")
	relative, err := filepath.Rel(assets, name)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
