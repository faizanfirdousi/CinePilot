package poller

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faizan/cinepilot/internal/db"
	"github.com/faizan/cinepilot/internal/logger"
)

// isOnline checks basic network connectivity (non-blocking, 2s timeout).
func isOnline() bool {
	conn, err := net.DialTimeout("tcp", "1.1.1.1:53", 2*time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// NewMovie is emitted for every new watchlist addition.
type NewMovie struct {
	LetterboxdID string
	Title        string
	Year         int
	AddedAt      time.Time
}

// Poller periodically scrapes the Letterboxd watchlist page and emits new movies.
type Poller struct {
	username string
	interval time.Duration
	db       *db.DB
	out      chan<- NewMovie
	client   *http.Client
}

// New creates a Poller. out receives new movies as they are discovered.
func New(username string, intervalMinutes int, database *db.DB, out chan<- NewMovie) *Poller {
	return &Poller{
		username: username,
		interval: time.Duration(intervalMinutes) * time.Minute,
		db:       database,
		out:      out,
		client: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
}

// Run starts the polling loop; blocks until ctx is cancelled.
func (p *Poller) Run(ctx context.Context) {
	logger.Infof("[poller] starting — user=%s interval=%s", p.username, p.interval)
	p.poll(ctx) // poll immediately on start

	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			logger.Infof("[poller] stopped")
			return
		case <-ticker.C:
			p.poll(ctx)
		}
	}
}

// RunOnce executes exactly one poll cycle and returns.
// Used by the `cinepilot poll` command for on-demand testing.
func (p *Poller) RunOnce(ctx context.Context) {
	logger.Infof("[poller] one-shot poll for user=%s", p.username)
	p.poll(ctx)
}

// poll fetches all pages of the watchlist and processes new movies.
func (p *Poller) poll(ctx context.Context) {
	// Laptop-friendly: skip if no network. Don't log spam, just note it quietly.
	if !isOnline() {
		logger.Infof("[poller] skipping poll — no network connection")
		return
	}

	logger.Infof("[poller] polling watchlist for user=%s", p.username)

	// First-run detection: if DB is empty, import everything as "existing"
	// so we don't download the entire backlog.
	total, err := p.db.CountAll()
	if err != nil {
		logger.Errorf("[poller] db count error: %v", err)
		return
	}
	isFirstRun := total == 0
	if isFirstRun {
		logger.Infof("[poller] FIRST RUN detected — importing current watchlist as baseline (will not download)")
		logger.Infof("[poller] Only movies added to your watchlist AFTER this point will be downloaded.")
	}

	page := 1
	totalFound := 0
	totalNew := 0

	for {
		url := fmt.Sprintf("https://letterboxd.com/%s/watchlist/page/%d/", p.username, page)
		logger.Debugf("[poller] fetching page %d: %s", page, url)

		movies, hasNext, err := p.fetchPage(ctx, url)
		if err != nil {
			logger.Warnf("[poller] page %d fetch failed: %v — stopping pagination", page, err)
			break
		}

		logger.Infof("[poller] page %d: found %d films", page, len(movies))
		totalFound += len(movies)

		allAlreadyTracked := true
		for _, movie := range movies {
			existing, err := p.db.GetByLetterboxdID(movie.LetterboxdID)
			if err != nil {
				logger.Errorf("[poller] db lookup error for %s: %v", movie.LetterboxdID, err)
				continue
			}
			if existing != nil {
				logger.Debugf("[poller]   already tracked: %s (%d) — status=%s", movie.Title, movie.Year, existing.Status)
				continue
			}

			// Determine status based on whether this is first run.
			status := db.StatusQueued
			if isFirstRun {
				status = db.StatusExisting
			}

			// New movie found on watchlist.
			allAlreadyTracked = false
			if isFirstRun {
				logger.Infof("[poller]   baseline: %s (%d) [skipping download]", movie.Title, movie.Year)
			} else {
				logger.Infof("[poller]   new: %s (%d)", movie.Title, movie.Year)
			}

			inserted, err := p.db.Upsert(&db.Movie{
				LetterboxdID:       movie.LetterboxdID,
				Title:              movie.Title,
				Year:               movie.Year,
				Status:             status,
				AddedToWatchlistAt: time.Now(),
			})
			if err != nil {
				logger.Errorf("[poller] db upsert failed for %s: %v", movie.Title, err)
				continue
			}
			if !inserted {
				continue // race
			}

			// Only emit to download pipeline if this is NOT a first-run baseline.
			if !isFirstRun {
				totalNew++
				logger.Infof("[poller] ✓ NEW watchlist movie queued: %s (%d)", movie.Title, movie.Year)

				nm := NewMovie{
					LetterboxdID: movie.LetterboxdID,
					Title:        movie.Title,
					Year:         movie.Year,
					AddedAt:      time.Now(),
				}
				select {
				case p.out <- nm:
				case <-ctx.Done():
					return
				}
			}
		}

		// Optimisation: if every movie on this page was already in DB,
		// everything on deeper pages will be too (watchlist is newest-first).
		if allAlreadyTracked && page > 1 {
			logger.Debugf("[poller] all movies on page %d already tracked — stopping pagination", page)
			break
		}

		if !hasNext {
			break
		}
		page++
	}

	logger.Infof("[poller] poll complete — scanned %d films, %d new", totalFound, totalNew)
}

// Letterboxd now uses React components. Film data is in:
//   data-item-name="Triangle (2009)"   — title + year together
//   data-item-slug="triangle-2009"     — stable unique ID
//
// We match data-item-name first (name always contains year in parens),
// then capture data-item-slug from the same element.
var (
	// Primary: name before slug in attribute order
	filmItemRe = regexp.MustCompile(`data-item-name="([^"]+\(\d{4}\))"[^>]*?data-item-slug="([^"]+)"`)
	// Fallback: slug before name
	filmItemReAlt = regexp.MustCompile(`data-item-slug="([^"]+)"[^>]*?data-item-name="([^"]+\(\d{4}\))"`)
	yearInNameRe  = regexp.MustCompile(`^(.*?)\s*\((\d{4})\)$`)
	nextPageRe    = regexp.MustCompile(`rel="next"`)
)

type scrapedMovie struct {
	LetterboxdID string // film slug, stable unique ID
	Title        string
	Year         int
}

// fetchPage fetches one watchlist page and returns movies + whether there's a next page.
func (p *Poller) fetchPage(ctx context.Context, url string) ([]scrapedMovie, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	// Letterboxd requires a real User-Agent or it returns 403.
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; cinepilot/1.0)")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("HTTP GET: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		// Page doesn't exist — we've gone past the last page.
		return nil, false, nil
	}
	if resp.StatusCode != 200 {
		return nil, false, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, false, fmt.Errorf("reading body: %w", err)
	}
	html := string(body)

	// Extract films from React component wrappers.
	// Each element looks like:
	//   data-item-name="Triangle (2009)" ... data-item-slug="triangle-2009"
	// or the reverse attribute order. We try both.
	type rawFilm struct{ name, slug string }
	rawFilms := make(map[string]rawFilm) // deduplicate by slug

	for _, m := range filmItemRe.FindAllStringSubmatch(html, -1) {
		name, slug := m[1], m[2]
		rawFilms[slug] = rawFilm{name, slug}
	}
	// Fallback for reversed attribute order
	for _, m := range filmItemReAlt.FindAllStringSubmatch(html, -1) {
		slug, name := m[1], m[2]
		if _, exists := rawFilms[slug]; !exists {
			rawFilms[slug] = rawFilm{name, slug}
		}
	}

	var movies []scrapedMovie
	for _, rf := range rawFilms {
		parts := yearInNameRe.FindStringSubmatch(rf.name)
		if len(parts) < 3 {
			logger.Debugf("[poller]   could not parse year from %q, skipping", rf.name)
			continue
		}
		title := htmlUnescape(strings.TrimSpace(parts[1]))
		year, _ := strconv.Atoi(parts[2])
		movies = append(movies, scrapedMovie{
			LetterboxdID: "letterboxd-film-" + rf.slug,
			Title:        title,
			Year:         year,
		})
	}

	logger.Debugf("[poller]   extracted %d unique films from page HTML", len(movies))

	// Check for a "Next" page link.
	hasNext := nextPageRe.MatchString(html)

	return movies, hasNext, nil
}

// htmlUnescape handles common HTML entities in film titles.
func htmlUnescape(s string) string {
	replacer := strings.NewReplacer(
		"&amp;", "&",
		"&lt;", "<",
		"&gt;", ">",
		"&quot;", `"`,
		"&#39;", "'",
		"&apos;", "'",
	)
	return replacer.Replace(s)
}
