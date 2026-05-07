package downloader

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/faizan/cinepilot/internal/config"
	"github.com/faizan/cinepilot/internal/logger"
)

// Downloader dispatches magnet links to qBittorrent.
type Downloader struct {
	cfg    config.DownloaderConfig
	client *http.Client
	cookie string // session cookie after login
}

// New creates a Downloader.
func New(cfg config.DownloaderConfig) *Downloader {
	return &Downloader{
		cfg: cfg,
		client: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
}

// IsOnline returns true if the machine can reach 1.1.1.1:53.
func IsOnline() bool {
	conn, err := net.DialTimeout("tcp", "1.1.1.1:53", 2*time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// HasEnoughDisk returns true if the movies directory has at least minGB free.
func HasEnoughDisk(path string, minGB int) (bool, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return false, fmt.Errorf("statfs %s: %w", path, err)
	}
	freeBytes := stat.Bavail * uint64(stat.Bsize)
	freeGB := int(freeBytes / (1024 * 1024 * 1024))
	return freeGB >= minGB, nil
}

// Add sends a magnet link to qBittorrent and returns the torrent hash.
func (d *Downloader) Add(ctx context.Context, magnetLink, savePath string) (string, error) {
	logger.Infof("[downloader] dispatching torrent to qBittorrent")
	logger.Debugf("[downloader]   save path: %s", savePath)
	logger.Debugf("[downloader]   magnet:    %s", magnetLink[:min(len(magnetLink), 80)]+"...")

	online := IsOnline()
	logger.Infof("[downloader] connectivity check: online=%v", online)
	if !online {
		return "", fmt.Errorf("no internet connection — torrent queued for next cycle")
	}

	ok, err := HasEnoughDisk(d.cfg.MoviesDir, d.cfg.MinFreeDiskGB)
	if err != nil {
		logger.Warnf("[downloader] disk check error: %v", err)
	} else {
		logger.Infof("[downloader] disk space check: enough=%v (min=%dGB required)", ok, d.cfg.MinFreeDiskGB)
		if !ok {
			return "", fmt.Errorf("insufficient disk space (< %d GB free)", d.cfg.MinFreeDiskGB)
		}
	}

	// Login if we don't have a session cookie.
	if d.cookie == "" {
		logger.Infof("[downloader] no session cookie — logging in to qBittorrent at %s", d.cfg.Host)
		if err := d.login(ctx); err != nil {
			return "", fmt.Errorf("qbittorrent login: %w", err)
		}
	} else {
		logger.Debugf("[downloader] reusing existing qBittorrent session")
	}

	hash, err := d.addTorrent(ctx, magnetLink, savePath)
	if err != nil {
		logger.Warnf("[downloader] first attempt failed: %v — re-logging in and retrying", err)
		// Cookie may have expired — retry once after re-login.
		d.cookie = ""
		if loginErr := d.login(ctx); loginErr != nil {
			return "", fmt.Errorf("re-login: %w", loginErr)
		}
		hash, err = d.addTorrent(ctx, magnetLink, savePath)
	}
	if err == nil {
		logger.Infof("[downloader] ✓ torrent successfully added | hash=%s", hash)
	}
	return hash, err
}

func (d *Downloader) login(ctx context.Context) error {
	host := strings.TrimRight(d.cfg.Host, "/")
	endpoint := host + "/api/v2/auth/login"

	form := url.Values{}
	form.Set("username", d.cfg.Username)
	form.Set("password", d.cfg.Password)

	logger.Debugf("[downloader] login POST → %s (user=%q)", endpoint, d.cfg.Username)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint,
		strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// qBittorrent 4.6+ requires Referer to match the host for CSRF protection.
	req.Header.Set("Referer", host+"/")
	req.Header.Set("Origin", host)

	resp, err := d.client.Do(req)
	if err != nil {
		return fmt.Errorf("login request: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	bodyStr := strings.TrimSpace(string(body))
	logger.Debugf("[downloader] login response HTTP %d body=%q", resp.StatusCode, bodyStr)

	// qBittorrent 5.x returns HTTP 204 (No Content) on success.
	// qBittorrent 4.x returns HTTP 200 with body "Ok.".
	if resp.StatusCode == http.StatusNoContent || bodyStr == "Ok." {
		// Login succeeded — fall through to cookie extraction.
	} else {
		switch bodyStr {
		case "Fails.":
			return fmt.Errorf("login failed: wrong username or password")
		case "":
			return fmt.Errorf("login failed: empty response (HTTP %d) — is qBittorrent Web UI enabled at %s?", resp.StatusCode, host)
		default:
			if strings.Contains(strings.ToLower(bodyStr), "ban") {
				return fmt.Errorf("login failed: IP banned by qBittorrent — wait a few minutes (response: %s)", bodyStr)
			}
			return fmt.Errorf("login failed: unexpected response %q (HTTP %d)", bodyStr, resp.StatusCode)
		}
	}

	// Extract session cookie.
	// qBittorrent 4.x: cookie name is "SID"
	// qBittorrent 5.x: cookie name is "QBT_SID_{port}" e.g. "QBT_SID_8080"
	for _, c := range resp.Cookies() {
		if c.Name == "SID" || strings.HasPrefix(c.Name, "QBT_SID") {
			d.cookie = c.Name + "=" + c.Value
			logger.Debugf("[downloader] qBittorrent login successful — session cookie: %s", c.Name)
			return nil
		}
	}
	// Log all cookies received to help diagnose unexpected cookie names.
	var cookieNames []string
	for _, c := range resp.Cookies() {
		cookieNames = append(cookieNames, c.Name)
	}
	return fmt.Errorf("login ok but no session cookie found (got cookies: %v) — check qBittorrent settings", cookieNames)
}

func (d *Downloader) addTorrent(ctx context.Context, magnetLink, savePath string) (string, error) {
	endpoint := strings.TrimRight(d.cfg.Host, "/") + "/api/v2/torrents/add"

	form := url.Values{}
	form.Set("urls", magnetLink)
	form.Set("savepath", savePath)
	form.Set("category", "cinepilot")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint,
		strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", d.cookie)

	resp, err := d.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("add torrent request: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	response := strings.TrimSpace(string(body))
	logger.Debugf("[downloader] addTorrent response HTTP %d body=%q", resp.StatusCode, response)

	// qBittorrent 4.x returns "Ok." on success.
	// qBittorrent 5.x returns JSON: {"added_torrent_ids":[...],"success_count":1,...}
	// "Conflict" means torrent already exists — treat as success.
	switch {
	case response == "Ok.":
		// qBit 4.x success
	case strings.Contains(response, `"success_count"`):
		// qBit 5.x success — parse to confirm
		if !strings.Contains(response, `"failure_count":0`) {
			return "", fmt.Errorf("qBittorrent reported failures: %s", response)
		}
	case response == "Conflict" || resp.StatusCode == http.StatusConflict:
		// Torrent already in qBittorrent — not an error
		logger.Infof("[downloader] torrent already in qBittorrent (duplicate) — treating as success")
	default:
		return "", fmt.Errorf("qBittorrent rejected torrent: %s", response)
	}

	// Extract hash from magnet link (xt=urn:btih:<hash>).
	hash := extractMagnetHash(magnetLink)
	logger.Infof("[downloader] torrent added — hash=%s path=%s", hash, savePath)
	return hash, nil
}

// extractMagnetHash parses the btih hash from a magnet URI.
func extractMagnetHash(magnet string) string {
	u, err := url.Parse(magnet)
	if err != nil {
		return ""
	}
	for _, xt := range u.Query()["xt"] {
		const prefix = "urn:btih:"
		if strings.HasPrefix(strings.ToLower(xt), prefix) {
			return strings.ToLower(xt[len(prefix):])
		}
	}
	return ""
}

// TorrentInfo represents the live status of a torrent from qBittorrent.
type TorrentInfo struct {
	Hash     string  `json:"hash"`
	Name     string  `json:"name"`
	Progress float64 `json:"progress"`
	State    string  `json:"state"`
	SavePath string  `json:"save_path"`
	Size     int64   `json:"size"`
}

// GetTorrentsStatus fetches the live status of all cinepilot torrents from qBittorrent.
func (d *Downloader) GetTorrentsStatus(ctx context.Context) ([]TorrentInfo, error) {
	if d.cookie == "" {
		if err := d.login(ctx); err != nil {
			return nil, fmt.Errorf("qbittorrent login: %w", err)
		}
	}

	endpoint := fmt.Sprintf("%s/api/v2/torrents/info?category=cinepilot", d.cfg.Host)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", d.cookie)

	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request info: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		// Session might have expired, clear cookie to force re-login next time
		d.cookie = ""
		return nil, fmt.Errorf("unauthorized (session expired)")
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	var torrents []TorrentInfo
	if err := json.NewDecoder(resp.Body).Decode(&torrents); err != nil {
		return nil, fmt.Errorf("decoding json: %w", err)
	}

	return torrents, nil
}
