package cleanup

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/faizan/cinepilot/internal/config"
	"github.com/faizan/cinepilot/internal/db"
	"github.com/faizan/cinepilot/internal/logger"
	"github.com/robfig/cron/v3"
)

// Daemon runs the cleanup cycle on a cron schedule.
type Daemon struct {
	cfg    config.CleanupConfig
	db     *db.DB
	cron   *cron.Cron
}

// New creates a cleanup Daemon.
func New(cfg config.CleanupConfig, database *db.DB) *Daemon {
	return &Daemon{
		cfg:  cfg,
		db:   database,
		cron: cron.New(),
	}
}

// Start registers the cron job, begins the scheduler, and runs one cleanup
// cycle shortly after startup — so missed nightly runs aren't permanently skipped.
func (d *Daemon) Start(ctx context.Context) error {
	_, err := d.cron.AddFunc(d.cfg.ScheduleCron, func() {
		if err := d.Run(ctx, false); err != nil {
			logger.Errorf("[cleanup] cycle failed: %v", err)
		}
	})
	if err != nil {
		return fmt.Errorf("registering cron job: %w", err)
	}
	d.cron.Start()
	logger.Infof("[cleanup] scheduled — cron=%q", d.cfg.ScheduleCron)

	// Run cleanup once 2 minutes after startup (laptop may have been asleep at schedule time).
	go func() {
		select {
		case <-time.After(2 * time.Minute):
			logger.Infof("[cleanup] running startup cycle")
			if err := d.Run(ctx, false); err != nil {
				logger.Errorf("[cleanup] startup cycle failed: %v", err)
			}
		case <-ctx.Done():
		}
	}()

	return nil
}

// Stop halts the cron scheduler.
func (d *Daemon) Stop() {
	d.cron.Stop()
}

// Run executes one cleanup cycle. If dryRun is true, no files are deleted.
func (d *Daemon) Run(ctx context.Context, dryRun bool) error {
	candidates, err := d.db.GetForCleanup(d.cfg.DeleteWatchedAfterDays, d.cfg.DeleteStaleAfterDays)
	if err != nil {
		return fmt.Errorf("querying cleanup candidates: %w", err)
	}
	if len(candidates) == 0 {
		logger.Infof("[cleanup] nothing to clean up")
		return nil
	}

	if d.cfg.NotifyBeforeDelete || dryRun {
		printSummary(candidates, dryRun)
	}
	if dryRun {
		return nil
	}

	for _, m := range candidates {
		if err := d.deleteMovie(m); err != nil {
			logger.Errorf("[cleanup] failed to delete %s (%d): %v", m.Title, m.Year, err)
			continue
		}
		logger.Infof("[cleanup] deleted: %s (%d)", m.Title, m.Year)
	}
	return nil
}

func (d *Daemon) deleteMovie(m *db.Movie) error {
	if m.FilePath != "" {
		if err := os.RemoveAll(m.FilePath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("removing file %s: %w", m.FilePath, err)
		}
	}
	return d.db.MarkDeleted(m.ID)
}

func printSummary(movies []*db.Movie, dryRun bool) {
	prefix := "[CLEANUP]"
	if dryRun {
		prefix = "[CLEANUP DRY-RUN]"
	}

	fmt.Printf("\n%s About to delete %d movie(s):\n", prefix, len(movies))
	for _, m := range movies {
		reason := deleteReason(m)
		fmt.Printf("  - %s (%d) — %s\n", m.Title, m.Year, reason)
	}
	if !dryRun {
		fmt.Println("  Run `cinepilot cleanup --dry-run` to preview without deleting.")
	}
	fmt.Println()
}

func deleteReason(m *db.Movie) string {
	switch m.Status {
	case db.StatusWatched:
		if m.WatchedAt != nil {
			return fmt.Sprintf("watched %s ago", roundDuration(time.Since(*m.WatchedAt)))
		}
		return "marked as watched"
	case db.StatusDownloaded:
		if m.DownloadedAt != nil {
			return fmt.Sprintf("downloaded %s ago, never marked watched", roundDuration(time.Since(*m.DownloadedAt)))
		}
		return "stale download"
	}
	return "eligible for cleanup"
}

func roundDuration(d time.Duration) string {
	days := int(d.Hours() / 24)
	if days == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", days)
}
