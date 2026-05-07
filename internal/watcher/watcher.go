package watcher

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/fsnotify/fsnotify"
	"github.com/faizan/cinepilot/internal/db"
	"github.com/faizan/cinepilot/internal/logger"
)

// videoExtensions that count as "accessed" events.
var videoExtensions = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true,
	".mov": true, ".m4v": true, ".ts": true,
}

// Watcher monitors the movies directory for file-open events and updates last_accessed_at.
type Watcher struct {
	dir      string
	db       *db.DB
	fsw      *fsnotify.Watcher
}

// New creates a filesystem watcher for the given directory.
func New(dir string, database *db.DB) (*Watcher, error) {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return &Watcher{dir: dir, db: database, fsw: fsw}, nil
}

// Run starts watching; blocks until ctx is cancelled.
func (w *Watcher) Run(ctx context.Context) error {
	if err := w.fsw.Add(w.dir); err != nil {
		return err
	}
	logger.Infof("[watcher] watching %s for file access events", w.dir)

	for {
		select {
		case <-ctx.Done():
			return w.fsw.Close()
		case event, ok := <-w.fsw.Events:
			if !ok {
				return nil
			}
			// We care about Read/Open-like events (Write is a proxy on Linux).
			if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) {
				ext := strings.ToLower(filepath.Ext(event.Name))
				if videoExtensions[ext] {
					logger.Debugf("[watcher] access detected: %s", event.Name)
					if err := w.db.UpdateLastAccessed(event.Name); err != nil {
						logger.Errorf("[watcher] db update failed: %v", err)
					}
				}
			}
		case err, ok := <-w.fsw.Errors:
			if !ok {
				return nil
			}
			logger.Errorf("[watcher] fsnotify error: %v", err)
		}
	}
}
