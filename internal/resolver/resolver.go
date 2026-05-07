package resolver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faizan/cinepilot/internal/config"
	"github.com/faizan/cinepilot/internal/logger"
	"github.com/faizan/cinepilot/internal/poller"
)

// Result holds a resolved torrent entry.
type Result struct {
	Title      string
	MagnetLink string
	Seeders    int
	Quality    string // e.g. "1080p"
}

// Resolver maps movie title+year → magnet link via Jackett.
type Resolver struct {
	cfg    config.ResolverConfig
	client *http.Client
}

// New creates a Resolver.
func New(cfg config.ResolverConfig) *Resolver {
	return &Resolver{
		cfg: cfg,
		client: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
}

// Resolve queries Jackett for the best torrent for the given movie.
func (r *Resolver) Resolve(ctx context.Context, movie poller.NewMovie) (*Result, error) {
	logger.Infof("[resolver] resolving: %q (%d)", movie.Title, movie.Year)

	results, err := r.queryJackett(ctx, movie.Title, movie.Year)
	if err != nil {
		return nil, fmt.Errorf("jackett query: %w", err)
	}
	logger.Infof("[resolver] got %d raw results from Jackett", len(results))

	if len(results) == 0 {
		return nil, fmt.Errorf("no results found")
	}

	best := r.pickBest(results)
	if best == nil {
		logger.Warnf("[resolver] no result met minimum seeder threshold (%d seeders). Top results:", r.cfg.MinSeeders)
		for i, res := range results {
			if i >= 5 { break }
			logger.Warnf("[resolver]   [%d] %s | quality=%s | seeders=%d", i+1, res.Title, res.Quality, res.Seeders)
		}
		return nil, fmt.Errorf("no result met minimum seeder threshold (%d)", r.cfg.MinSeeders)
	}

	logger.Infof("[resolver] ✓ best match: %q | quality=%s | seeders=%d", best.Title, best.Quality, best.Seeders)
	return best, nil
}

// jackettResponse mirrors the Jackett /results JSON response.
type jackettResponse struct {
	Results []jackettResult `json:"Results"`
}

type jackettResult struct {
	Title      string `json:"Title"`
	MagnetUri  string `json:"MagnetUri"`
	Seeders    int    `json:"Seeders"`
	Year       int    `json:"Year"`
}

func (r *Resolver) queryJackett(ctx context.Context, title string, year int) ([]Result, error) {
	endpoint := fmt.Sprintf("%s/api/v2.0/indexers/all/results", strings.TrimRight(r.cfg.JackettURL, "/"))
	query := fmt.Sprintf(`"%s" %d`, title, year)

	params := url.Values{}
	params.Set("apikey", r.cfg.JackettAPIKey)
	params.Set("Query", query)
	params.Set("Category[]", "2000")

	fullURL := endpoint + "?" + params.Encode()
	logger.Infof("[resolver] querying Jackett: query=%q url=%s", query, endpoint)
	logger.Debugf("[resolver] full Jackett URL: %s", fullURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("HTTP request: %w", err)
	}
	defer resp.Body.Close()

	logger.Debugf("[resolver] Jackett HTTP %d", resp.StatusCode)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jackett returned HTTP %d", resp.StatusCode)
	}

	var jr jackettResponse
	if err := json.NewDecoder(resp.Body).Decode(&jr); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	logger.Infof("[resolver] Jackett returned %d raw results", len(jr.Results))

	var results []Result
	for _, item := range jr.Results {
		// Strict year check
		if item.Year != 0 && item.Year != year {
			logger.Debugf("[resolver]   skip %q — year mismatch: got %d want %d", item.Title, item.Year, year)
			continue
		}
		if item.MagnetUri == "" {
			logger.Debugf("[resolver]   skip %q — no magnet URI", item.Title)
			continue
		}
		q := extractQuality(item.Title)
		logger.Debugf("[resolver]   candidate: %q | quality=%s | seeders=%d", item.Title, q, item.Seeders)
		results = append(results, Result{
			Title:      item.Title,
			MagnetLink: item.MagnetUri,
			Seeders:    item.Seeders,
			Quality:    q,
		})
	}

	return results, nil
}

// pickBest selects the best result according to preferred quality order and seeder count.
func (r *Resolver) pickBest(results []Result) *Result {
	// Build quality priority map.
	priority := make(map[string]int, len(r.cfg.PreferredQuality))
	for i, q := range r.cfg.PreferredQuality {
		priority[strings.ToLower(q)] = i
	}

	// Filter by minimum seeders.
	var candidates []Result
	for _, res := range results {
		if res.Seeders >= r.cfg.MinSeeders {
			candidates = append(candidates, res)
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	sort.Slice(candidates, func(i, j int) bool {
		pi, pj := qualityPriority(candidates[i].Quality, priority), qualityPriority(candidates[j].Quality, priority)
		if pi != pj {
			return pi < pj // lower index = higher priority
		}
		return candidates[i].Seeders > candidates[j].Seeders // tie-break by seeders
	})

	best := candidates[0]
	return &best
}

var qualityTokens = []string{"2160p", "4k", "1080p", "720p", "480p", "360p"}

// extractQuality detects the resolution tag from a torrent title.
func extractQuality(title string) string {
	lower := strings.ToLower(title)
	for _, q := range qualityTokens {
		if strings.Contains(lower, q) {
			// Normalise 4k → 4K
			if q == "4k" {
				return "4K"
			}
			return strings.ToUpper(q[:len(q)-1]) + q[len(q)-1:] // e.g. "1080p"
		}
	}
	return "unknown"
}

func qualityPriority(quality string, priority map[string]int) int {
	if p, ok := priority[strings.ToLower(quality)]; ok {
		return p
	}
	return len(priority) + 1 // unknown quality goes last
}

// --- dummy helper used in tests / future AI integration ---
func yearStr(y int) string { return strconv.Itoa(y) }
var _ = yearStr // suppress unused warning
