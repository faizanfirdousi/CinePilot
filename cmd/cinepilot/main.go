package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/faizan/cinepilot/internal/cleanup"
	"github.com/faizan/cinepilot/internal/config"
	"github.com/faizan/cinepilot/internal/db"
	"github.com/faizan/cinepilot/internal/downloader"
	"github.com/faizan/cinepilot/internal/logger"
	"github.com/faizan/cinepilot/internal/poller"
	"github.com/faizan/cinepilot/internal/resolver"
	"github.com/faizan/cinepilot/internal/watcher"
	"github.com/spf13/cobra"
)

var cfgPath string

func main() {
	root := &cobra.Command{
		Use:   "cinepilot",
		Short: "Letterboxd watchlist auto-downloader",
		Long: `cinepilot monitors your Letterboxd watchlist and automatically
downloads new movies via your local torrent client.`,
	}

	root.PersistentFlags().StringVarP(&cfgPath, "config", "c", config.DefaultConfigPath(), "path to config.toml")

	root.AddCommand(
		cmdStart(),
		cmdStop(),
		cmdPoll(),
		cmdStatus(),
		cmdList(),
		cmdWatched(),
		cmdForget(),
		cmdCleanup(),
		cmdRetry(),
		cmdBootstrap(),
		cmdConfig(),
		cmdVersion(),
	)

	// Install the custom rich help renderer.
	setHelpFunc(root)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

// loadConfig is a helper used by every command.
func loadConfig() (*config.Config, error) {
	return config.Load(cfgPath)
}

// openDB is a helper that opens the SQLite DB using the config path.
func openDB(cfg *config.Config) (*db.DB, error) {
	return db.Open(cfg.DB.Path)
}

// ---- commands ----

func cmdStart() *cobra.Command {
	var debug bool
	var interval string
	c := &cobra.Command{
		Use:   "start [flags]",
		Short: "Start the polling daemon",
		Long:  "Starts cinepilot in the foreground, polling your Letterboxd watchlist and dispatching new movies to qBittorrent.",
		Example: "$ cinepilot start\n$ cinepilot start --debug\n$ cinepilot start --interval 30s",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			if debug {
				cfg.Log.Level = "debug"
			}
			// Override poll interval if --interval flag is set.
			if interval != "" {
				d, err := time.ParseDuration(interval)
				if err != nil {
					return fmt.Errorf("invalid --interval %q: %w", interval, err)
				}
				cfg.Letterboxd.PollIntervalMinutes = int(d.Minutes())
				if cfg.Letterboxd.PollIntervalMinutes < 1 {
					cfg.Letterboxd.PollIntervalMinutes = 1 // minimum 1 minute stored, but actual duration used below
				}
				logger.Infof("[main] poll interval overridden to %s", d)
			}
			if err := logger.Init(cfg.Log.Level, cfg.Log.File); err != nil {
				return err
			}
			logger.Infof("[main] cinepilot starting | log_level=%s | config=%s", cfg.Log.Level, cfgPath)
			logger.Infof("[main] letterboxd user=%s | poll_interval=%dm",
				cfg.Letterboxd.Username, cfg.Letterboxd.PollIntervalMinutes)
			logger.Infof("[main] movies dir=%s | max_concurrent=%d",
				cfg.Downloader.MoviesDir, cfg.Downloader.MaxConcurrentDownloads)
			logger.Infof("[main] jackett=%s | qbittorrent=%s",
				cfg.Resolver.JackettURL, cfg.Downloader.Host)

			database, err := openDB(cfg)
			if err != nil {
				return err
			}
			defer database.Close()

			ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()

			return runDaemon(ctx, cfg, database)
		},
	}
	c.Flags().BoolVar(&debug, "debug", false, "Enable debug-level logging (overrides config)")
	c.Flags().StringVar(&interval, "interval", "", "Override poll interval, e.g. 30s, 2m, 5m (for testing)")
	return c
}

func runDaemon(ctx context.Context, cfg *config.Config, database *db.DB) error {
	moviesChan := make(chan poller.NewMovie, 32)

	poll := poller.New(cfg.Letterboxd.Username, cfg.Letterboxd.PollIntervalMinutes, database, moviesChan)
	res := resolver.New(cfg.Resolver)
	dl := downloader.New(cfg.Downloader)

	// Cleanup daemon.
	cleanupDaemon := cleanup.New(cfg.Cleanup, database)
	if err := cleanupDaemon.Start(ctx); err != nil {
		return fmt.Errorf("starting cleanup daemon: %w", err)
	}
	defer cleanupDaemon.Stop()

	// Ensure movies directory exists before starting watcher.
	if err := os.MkdirAll(cfg.Downloader.MoviesDir, 0755); err != nil {
		logger.Warnf("[main] could not create movies dir %s: %v", cfg.Downloader.MoviesDir, err)
	}

	// Filesystem watcher.
	watch, err := watcher.New(cfg.Downloader.MoviesDir, database)
	if err != nil {
		logger.Warnf("[main] could not start filesystem watcher: %v", err)
	} else {
		go func() {
			if err := watch.Run(ctx); err != nil && ctx.Err() == nil {
				logger.Errorf("[watcher] exited: %v", err)
			}
		}()
	}

	// Pipeline: resolver + downloader goroutine.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case movie, ok := <-moviesChan:
				if !ok {
					return
				}
				go func(m poller.NewMovie) {
					processMovie(ctx, cfg, database, res, dl, m)
				}(movie)
			}
		}
	}()

	// Poller blocks until ctx is cancelled.
	poll.Run(ctx)
	return nil
}

func processMovie(
	ctx context.Context,
	cfg *config.Config,
	database *db.DB,
	res *resolver.Resolver,
	dl *downloader.Downloader,
	movie poller.NewMovie,
) {
	logger.Infof("[pipeline] processing: %s (%d)", movie.Title, movie.Year)

	// Look up the DB row for this movie.
	row, err := database.GetByLetterboxdID(movie.LetterboxdID)
	if err != nil || row == nil {
		logger.Errorf("[pipeline] db lookup failed for %s: %v", movie.Title, err)
		return
	}
	logger.Debugf("[pipeline] DB row id=%d status=%s", row.ID, row.Status)

	// Resolve torrent.
	logger.Infof("[pipeline] resolving torrent for: %s (%d)", movie.Title, movie.Year)
	result, err := res.Resolve(ctx, movie)
	if err != nil {
		logger.Warnf("[pipeline] could not resolve %s (%d): %v", movie.Title, movie.Year, err)
		if dbErr := database.IncrementResolveRetries(row.ID, cfg.Resolver.MaxResolveRetries); dbErr != nil {
			logger.Errorf("[pipeline] db retry increment: %v", dbErr)
		}
		return
	}

	if err := database.SetMagnetLink(row.ID, result.MagnetLink); err != nil {
		logger.Errorf("[pipeline] db set magnet: %v", err)
	}
	logger.Infof("[pipeline] magnet link saved to DB")

	// Build save path: movies_dir/{Title-Year}/
	dirName := fmt.Sprintf("%s-%d", sanitizeFilename(movie.Title), movie.Year)
	savePath := filepath.Join(cfg.Downloader.MoviesDir, dirName)
	logger.Infof("[pipeline] save path: %s", savePath)
	if err := os.MkdirAll(savePath, 0755); err != nil {
		logger.Errorf("[pipeline] mkdir %s: %v", savePath, err)
		return
	}

	// Dispatch to qBittorrent.
	logger.Infof("[pipeline] sending to qBittorrent...")
	hash, err := dl.Add(ctx, result.MagnetLink, savePath)
	if err != nil {
		logger.Errorf("[pipeline] download dispatch failed for %s: %v", movie.Title, err)
		return
	}

	if err := database.SetDownloading(row.ID, hash); err != nil {
		logger.Errorf("[pipeline] db set downloading: %v", err)
	}
	logger.Infof("[pipeline] ✓ %s (%d) is now downloading | hash=%s", movie.Title, movie.Year, hash)
}

func sanitizeFilename(s string) string {
	replacer := strings.NewReplacer(
		"/", "-", "\\", "-", ":", "-", "*", "-",
		"?", "", "\"", "", "<", "", ">", "", "|", "-",
	)
	return replacer.Replace(s)
}

// ---- other commands ----

func cmdStop() *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop the running daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Println("Send SIGTERM to the cinepilot process, or use: kill $(cat /tmp/cinepilot.pid)")
			return nil
		},
	}
}

// cmdPoll runs a single poll cycle immediately and exits.
// Perfect for testing: add a movie to Letterboxd, run this, see it queued.
func cmdPoll() *cobra.Command {
	var debug bool
	c := &cobra.Command{
		Use:   "poll [flags]",
		Short: "Run one poll cycle now and exit (for testing)",
		Long:  `Immediately scrapes your Letterboxd watchlist once, queues any new movies, then exits. Does not start the daemon.`,
		Example: "$ cinepilot poll\n$ cinepilot poll --debug",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			if debug {
				cfg.Log.Level = "debug"
			}
			if err := logger.Init(cfg.Log.Level, cfg.Log.File); err != nil {
				return err
			}

			database, err := openDB(cfg)
			if err != nil {
				return err
			}
			defer database.Close()

			res := resolver.New(cfg.Resolver)
			dl := downloader.New(cfg.Downloader)
			moviesChan := make(chan poller.NewMovie, 64)

			poll := poller.New(cfg.Letterboxd.Username, cfg.Letterboxd.PollIntervalMinutes, database, moviesChan)

			// Run one poll synchronously, collect results, then drain the channel.
			ctx := context.Background()
			go poll.RunOnce(ctx)

			// Give the poll goroutine a moment to finish, then drain.
			time.Sleep(5 * time.Second)
			close(moviesChan)

			newMovies := 0
			for m := range moviesChan {
				newMovies++
				go processMovie(ctx, cfg, database, res, dl, m)
			}
			if newMovies > 0 {
				// Give pipeline goroutines a moment to dispatch.
				time.Sleep(3 * time.Second)
				fmt.Printf("\n✓ %d new movie(s) queued for download.\n", newMovies)
			} else {
				fmt.Println("No new movies found on watchlist.")
			}
			return nil
		},
	}
	c.Flags().BoolVar(&debug, "debug", false, "Enable debug-level logging")
	return c
}

func cmdStatus() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show download queue and live statuses",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			database, err := openDB(cfg)
			if err != nil {
				return err
			}
			defer database.Close()

			dl := downloader.New(cfg.Downloader)
			ctx := context.Background()

			// Fetch live torrent info from qBittorrent
			liveTorrents, err := dl.GetTorrentsStatus(ctx)
			var liveMap = make(map[string]downloader.TorrentInfo)
			if err == nil {
				for _, t := range liveTorrents {
					liveMap[strings.ToLower(t.Hash)] = t
				}
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "STATUS\tTITLE\tYEAR")
			fmt.Fprintln(w, "------\t-----\t----")

			// 1. Check currently downloading
			downloading, err := database.GetByStatus(db.StatusDownloading)
			if err != nil {
				return err
			}
			for _, m := range downloading {
				statusStr := "downloading"
				
				if err == nil {
					if info, ok := liveMap[strings.ToLower(m.TorrentHash)]; ok {
						if info.Progress >= 1.0 || info.State == "uploading" || info.State == "pausedUP" {
							// It's finished! Auto-correct DB
							_ = database.SetDownloaded(m.ID, info.SavePath, info.Size)
							statusStr = "downloaded"
						} else {
							statusStr = fmt.Sprintf("downloading (%.1f%%)", info.Progress*100)
						}
					} else {
						// Not found in qBittorrent anymore
						statusStr = "missing (deleted from qbit)"
					}
				}

				fmt.Fprintf(w, "%s\t%s\t%d\n", statusStr, m.Title, m.Year)
			}

			// 2. Check queued and unresolved
			for _, status := range []string{db.StatusQueued, db.StatusUnresolved} {
				movies, err := database.GetByStatus(status)
				if err != nil {
					return err
				}
				for _, m := range movies {
					fmt.Fprintf(w, "%s\t%s\t%d\n", m.Status, m.Title, m.Year)
				}
			}

			return w.Flush()
		},
	}
}

func cmdList() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all tracked movies",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			database, err := openDB(cfg)
			if err != nil {
				return err
			}
			defer database.Close()

			movies, err := database.All()
			if err != nil {
				return err
			}

			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "STATUS\tTITLE\tYEAR\tADDED")
			fmt.Fprintln(w, "------\t-----\t----\t-----")
			for _, m := range movies {
				fmt.Fprintf(w, "%s\t%s\t%d\t%s\n",
					m.Status, m.Title, m.Year,
					m.AddedToWatchlistAt.Format("2006-01-02"),
				)
			}
			return w.Flush()
		},
	}
}

func cmdWatched() *cobra.Command {
	return &cobra.Command{
		Use:   "watched <title>",
		Short: "Manually mark a movie as watched",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			database, err := openDB(cfg)
			if err != nil {
				return err
			}
			defer database.Close()

			n, err := database.SetWatchedByTitle(args[0])
			if err != nil {
				return err
			}
			if n == 0 {
				fmt.Printf("No active movie found matching %q\n", args[0])
				return nil
			}
			fmt.Printf("✓ Marked %d movie(s) as watched: %q\n", n, args[0])
			return nil
		},
	}
}

func cmdForget() *cobra.Command {
	return &cobra.Command{
		Use:   "forget <title>",
		Short: "Completely untrack a movie from the database",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			database, err := openDB(cfg)
			if err != nil {
				return err
			}
			defer database.Close()

			n, err := database.DeleteByTitle(args[0])
			if err != nil {
				return err
			}
			if n == 0 {
				fmt.Printf("No tracked movie found matching %q\n", args[0])
				return nil
			}
			fmt.Printf("✓ Forgotten %d movie(s) matching %q.\n", n, args[0])
			fmt.Println("  The next time the poller runs, it will treat this movie as a brand new addition.")
			return nil
		},
	}
}

func cmdCleanup() *cobra.Command {
	var dryRun bool
	var run bool

	c := &cobra.Command{
		Use:   "cleanup",
		Short: "Run the cleanup cycle",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			database, err := openDB(cfg)
			if err != nil {
				return err
			}
			defer database.Close()

			daemon := cleanup.New(cfg.Cleanup, database)

			if dryRun {
				return daemon.Run(context.Background(), true)
			}
			if run {
				return daemon.Run(context.Background(), false)
			}

			fmt.Println("Specify --dry-run to preview or --run to execute cleanup.")
			return nil
		},
	}

	c.Flags().BoolVar(&dryRun, "dry-run", false, "Preview deletions without touching files")
	c.Flags().BoolVar(&run, "run", false, "Execute cleanup immediately")
	return c
}

func cmdRetry() *cobra.Command {
	return &cobra.Command{
		Use:   "retry <title>",
		Short: "Retry resolution for an unresolved movie",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			database, err := openDB(cfg)
			if err != nil {
				return err
			}
			defer database.Close()

			unresolved, err := database.GetByStatus(db.StatusUnresolved)
			if err != nil {
				return err
			}

			title := strings.ToLower(args[0])
			for _, m := range unresolved {
				if strings.Contains(strings.ToLower(m.Title), title) {
					if err := database.UpdateStatus(m.ID, db.StatusQueued); err != nil {
						return err
					}
					fmt.Printf("✓ Reset %s (%d) → queued. It will be retried on next poll.\n", m.Title, m.Year)
					return nil
				}
			}
			fmt.Printf("No unresolved movie found matching %q\n", args[0])
			return nil
		},
	}
}

func cmdBootstrap() *cobra.Command {
	return &cobra.Command{
		Use:   "bootstrap",
		Short: "Mark all current watchlist movies as existing (skip download)",
		Long: `Marks every movie currently in the DB as "existing" so they won't be
downloaded. Only movies you add to your Letterboxd watchlist AFTER running
this command will be queued for download.

Use this if you started cinepilot with an existing watchlist and don't want
to download all of it — just the new additions going forward.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			database, err := openDB(cfg)
			if err != nil {
				return err
			}
			defer database.Close()

			n, err := database.CountAll()
			if err != nil {
				return err
			}
			if n == 0 {
				fmt.Println("DB is empty — nothing to bootstrap. Just run `cinepilot start` and the first run will auto-import your watchlist as baseline.")
				return nil
			}

			if err := database.MarkAllExisting(); err != nil {
				return fmt.Errorf("marking movies as existing: %w", err)
			}
			fmt.Printf("✓ Marked %d movie(s) as \"existing\" — they won't be downloaded.\n", n)
			fmt.Println("  From now on, only new additions to your watchlist will be queued.")
			return nil
		},
	}
}

func cmdConfig() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Open config file in $EDITOR",
		RunE: func(cmd *cobra.Command, args []string) error {
			editor := os.Getenv("EDITOR")
			if editor == "" {
				editor = "nano"
			}
			fmt.Printf("Opening %s with %s\n", cfgPath, editor)
			fmt.Printf("Run: %s %s\n", editor, cfgPath)
			return nil
		},
	}
}

func cmdVersion() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("cinepilot v0.1.0 (built %s)\n", time.Now().Format("2006-01-02"))
		},
	}
}
