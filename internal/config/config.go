package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Letterboxd LetterboxdConfig `toml:"letterboxd"`
	Resolver   ResolverConfig   `toml:"resolver"`
	Downloader DownloaderConfig `toml:"downloader"`
	Cleanup    CleanupConfig    `toml:"cleanup"`
	DB         DBConfig         `toml:"db"`
	Log        LogConfig        `toml:"log"`
}

type LetterboxdConfig struct {
	Username            string `toml:"username"`
	PollIntervalMinutes int    `toml:"poll_interval_minutes"`
}

type ResolverConfig struct {
	JackettURL        string   `toml:"jackett_url"`
	JackettAPIKey     string   `toml:"jackett_api_key"`
	PreferredQuality  []string `toml:"preferred_quality"`
	MinSeeders        int      `toml:"min_seeders"`
	MaxResolveRetries int      `toml:"max_resolve_retries"`
}

type DownloaderConfig struct {
	Client                string `toml:"client"`
	Host                  string `toml:"host"`
	Username              string `toml:"username"`
	Password              string `toml:"password"`
	MoviesDir             string `toml:"movies_dir"`
	MaxConcurrentDownloads int   `toml:"max_concurrent_downloads"`
	MinFreeDiskGB         int    `toml:"min_free_disk_gb"`
}

type CleanupConfig struct {
	ScheduleCron           string `toml:"schedule_cron"`
	DeleteWatchedAfterDays int    `toml:"delete_watched_after_days"`
	DeleteStaleAfterDays   int    `toml:"delete_stale_after_days"`
	DryRunDefault          bool   `toml:"dry_run_default"`
	NotifyBeforeDelete     bool   `toml:"notify_before_delete"`
}

type DBConfig struct {
	Path string `toml:"path"`
}

type LogConfig struct {
	Level string `toml:"level"`
	File  string `toml:"file"`
}

// DefaultConfigPath returns ~/.config/cinepilot/config.toml
func DefaultConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "cinepilot", "config.toml")
}

// Load reads and parses the config file at the given path.
func Load(path string) (*Config, error) {
	// Expand ~ in path
	if len(path) > 1 && path[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolving home dir: %w", err)
		}
		path = filepath.Join(home, path[2:])
	}

	cfg := defaults()
	if _, err := toml.DecodeFile(path, cfg); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	return cfg, nil
}

func defaults() *Config {
	home, _ := os.UserHomeDir()
	return &Config{
		Letterboxd: LetterboxdConfig{
			PollIntervalMinutes: 30, // laptop: 30m is plenty, reduces network chatter
		},
		Resolver: ResolverConfig{
			JackettURL:        "http://localhost:9117",
			PreferredQuality:  []string{"1080p", "720p", "4K"},
			MinSeeders:        5,
			MaxResolveRetries: 3,
		},
		Downloader: DownloaderConfig{
			Client:                 "qbittorrent",
			Host:                   "http://localhost:8080",
			Username:               "admin",
			MoviesDir:              filepath.Join(home, "Movies"),
			MaxConcurrentDownloads: 1,  // laptop: 1 at a time, don't saturate the connection
			MinFreeDiskGB:          20, // laptop: stricter disk guard
		},
		Cleanup: CleanupConfig{
			// 8 PM daily — laptop is likely on and user is home, not 2 AM when it's asleep.
			ScheduleCron:           "0 20 * * *",
			DeleteWatchedAfterDays: 14, // give yourself 2 weeks to actually watch it
			DeleteStaleAfterDays:   90, // 3 months before cleaning up un-watched downloads
			DryRunDefault:          false,
			NotifyBeforeDelete:     true,
		},
		DB: DBConfig{
			Path: filepath.Join(home, ".config", "cinepilot", "state.db"),
		},
		Log: LogConfig{
			Level: "info",
			File:  filepath.Join(home, ".config", "cinepilot", "cinepilot.log"),
		},
	}
}

func (c *Config) validate() error {
	if c.Letterboxd.Username == "" {
		return fmt.Errorf("letterboxd.username is required")
	}
	if c.Downloader.MoviesDir == "" {
		return fmt.Errorf("downloader.movies_dir is required")
	}
	return nil
}
