package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Status values for the movies table.
const (
	StatusExisting    = "existing"    // was already in watchlist on first run — never downloaded
	StatusUnresolved  = "unresolved"
	StatusQueued      = "queued"
	StatusDownloading = "downloading"
	StatusDownloaded  = "downloaded"
	StatusWatched     = "watched"
	StatusDeleted     = "deleted"
)

// Movie represents a row in the movies table.
type Movie struct {
	ID                  int64
	LetterboxdID        string
	Title               string
	Year                int
	Status              string
	MagnetLink          string
	TorrentHash         string
	FilePath            string
	FileSizeMB          int64
	AddedToWatchlistAt  time.Time
	QueuedAt            *time.Time
	DownloadedAt        *time.Time
	WatchedAt           *time.Time
	LastAccessedAt      *time.Time
	ResolveRetries      int
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// DB wraps the sql.DB connection.
type DB struct {
	conn *sql.DB
}

// Open opens (or creates) the SQLite database at the given path.
func Open(path string) (*DB, error) {
	// Expand ~
	if len(path) > 1 && path[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolving home: %w", err)
		}
		path = filepath.Join(home, path[2:])
	}

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, fmt.Errorf("creating db dir: %w", err)
	}

	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("opening sqlite: %w", err)
	}
	conn.SetMaxOpenConns(1) // SQLite is single-writer

	d := &DB{conn: conn}
	if err := d.migrate(); err != nil {
		return nil, fmt.Errorf("running migrations: %w", err)
	}
	return d, nil
}

// Close closes the underlying connection.
func (d *DB) Close() error {
	return d.conn.Close()
}

func (d *DB) migrate() error {
	_, err := d.conn.Exec(`
		CREATE TABLE IF NOT EXISTS movies (
			id                      INTEGER PRIMARY KEY AUTOINCREMENT,
			letterboxd_id           TEXT    UNIQUE NOT NULL,
			title                   TEXT    NOT NULL,
			year                    INTEGER NOT NULL,
			status                  TEXT    NOT NULL DEFAULT 'queued',
			magnet_link             TEXT,
			torrent_hash            TEXT,
			file_path               TEXT,
			file_size_mb            INTEGER,
			added_to_watchlist_at   DATETIME NOT NULL,
			queued_at               DATETIME,
			downloaded_at           DATETIME,
			watched_at              DATETIME,
			last_accessed_at        DATETIME,
			resolve_retries         INTEGER DEFAULT 0,
			created_at              DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at              DATETIME DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TRIGGER IF NOT EXISTS movies_updated_at
		AFTER UPDATE ON movies
		BEGIN
			UPDATE movies SET updated_at = CURRENT_TIMESTAMP WHERE id = NEW.id;
		END;
	`)
	return err
}

// CountAll returns the total number of tracked movies (any status).
func (d *DB) CountAll() (int, error) {
	var n int
	err := d.conn.QueryRow(`SELECT COUNT(*) FROM movies`).Scan(&n)
	return n, err
}

// MarkAllExisting resets all non-deleted movies to status="existing".
// Used by the bootstrap command to un-queue the current watchlist.
func (d *DB) MarkAllExisting() error {
	_, err := d.conn.Exec(`UPDATE movies SET status = ? WHERE status != ?`, StatusExisting, StatusDeleted)
	return err
}

// Upsert inserts a new movie or ignores if the letterboxd_id already exists.
// Returns true if a new row was inserted.
func (d *DB) Upsert(m *Movie) (inserted bool, err error) {
	res, err := d.conn.Exec(`
		INSERT OR IGNORE INTO movies
			(letterboxd_id, title, year, status, added_to_watchlist_at)
		VALUES (?, ?, ?, ?, ?)`,
		m.LetterboxdID, m.Title, m.Year, m.Status, m.AddedToWatchlistAt,
	)
	if err != nil {
		return false, fmt.Errorf("upsert movie: %w", err)
	}
	rows, _ := res.RowsAffected()
	return rows > 0, nil
}

// DeleteByTitle completely removes a movie from the database matching the title (case-insensitive substring).
// Returns the number of rows deleted.
func (d *DB) DeleteByTitle(title string) (int64, error) {
	likePattern := "%" + title + "%"
	res, err := d.conn.Exec(`DELETE FROM movies WHERE title LIKE ?`, likePattern)
	if err != nil {
		return 0, fmt.Errorf("deleting movie by title: %w", err)
	}
	return res.RowsAffected()
}

// GetByLetterboxdID returns the movie with the given Letterboxd ID, or nil if not found.
func (d *DB) GetByLetterboxdID(id string) (*Movie, error) {
	row := d.conn.QueryRow(
		`SELECT id, letterboxd_id, title, year, status, magnet_link, torrent_hash,
		        file_path, file_size_mb, added_to_watchlist_at, queued_at, downloaded_at,
		        watched_at, last_accessed_at, resolve_retries, created_at, updated_at
		 FROM movies WHERE letterboxd_id = ?`, id,
	)
	return scanMovie(row)
}

// GetByStatus returns all movies with the given status.
func (d *DB) GetByStatus(status string) ([]*Movie, error) {
	rows, err := d.conn.Query(
		`SELECT id, letterboxd_id, title, year, status, magnet_link, torrent_hash,
		        file_path, file_size_mb, added_to_watchlist_at, queued_at, downloaded_at,
		        watched_at, last_accessed_at, resolve_retries, created_at, updated_at
		 FROM movies WHERE status = ? ORDER BY added_to_watchlist_at DESC`, status,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMovies(rows)
}

// All returns every tracked movie.
func (d *DB) All() ([]*Movie, error) {
	rows, err := d.conn.Query(
		`SELECT id, letterboxd_id, title, year, status, magnet_link, torrent_hash,
		        file_path, file_size_mb, added_to_watchlist_at, queued_at, downloaded_at,
		        watched_at, last_accessed_at, resolve_retries, created_at, updated_at
		 FROM movies ORDER BY added_to_watchlist_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMovies(rows)
}

// UpdateStatus sets the status for a movie by ID.
func (d *DB) UpdateStatus(id int64, status string) error {
	_, err := d.conn.Exec(`UPDATE movies SET status = ? WHERE id = ?`, status, id)
	return err
}

// SetMagnetLink stores the resolved magnet link and marks status = queued.
func (d *DB) SetMagnetLink(id int64, magnet string) error {
	now := time.Now()
	_, err := d.conn.Exec(
		`UPDATE movies SET magnet_link = ?, status = ?, queued_at = ? WHERE id = ?`,
		magnet, StatusQueued, now, id,
	)
	return err
}

// SetDownloading marks the movie as downloading with its torrent hash.
func (d *DB) SetDownloading(id int64, hash string) error {
	_, err := d.conn.Exec(
		`UPDATE movies SET status = ?, torrent_hash = ? WHERE id = ?`,
		StatusDownloading, hash, id,
	)
	return err
}

// SetDownloaded marks the movie as downloaded with file path and size.
func (d *DB) SetDownloaded(id int64, filePath string, sizeMB int64) error {
	now := time.Now()
	_, err := d.conn.Exec(
		`UPDATE movies SET status = ?, file_path = ?, file_size_mb = ?, downloaded_at = ? WHERE id = ?`,
		StatusDownloaded, filePath, sizeMB, now, id,
	)
	return err
}

// SetWatched marks the movie as watched.
func (d *DB) SetWatched(letterboxdID string) error {
	now := time.Now()
	_, err := d.conn.Exec(
		`UPDATE movies SET status = ?, watched_at = ? WHERE letterboxd_id = ?`,
		StatusWatched, now, letterboxdID,
	)
	return err
}

// SetWatchedByTitle marks a movie as watched by (partial) title match.
func (d *DB) SetWatchedByTitle(title string) (int64, error) {
	now := time.Now()
	res, err := d.conn.Exec(
		`UPDATE movies SET status = ?, watched_at = ?
		 WHERE lower(title) = lower(?) AND status NOT IN ('deleted', 'watched')`,
		StatusWatched, now, title,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// IncrementResolveRetries bumps the retry counter and optionally marks unresolved.
func (d *DB) IncrementResolveRetries(id int64, maxRetries int) error {
	_, err := d.conn.Exec(`
		UPDATE movies
		SET resolve_retries = resolve_retries + 1,
		    status = CASE WHEN resolve_retries + 1 >= ? THEN 'unresolved' ELSE status END
		WHERE id = ?`, maxRetries, id,
	)
	return err
}

// UpdateLastAccessed updates last_accessed_at for the given file path.
func (d *DB) UpdateLastAccessed(filePath string) error {
	now := time.Now()
	_, err := d.conn.Exec(
		`UPDATE movies SET last_accessed_at = ? WHERE file_path = ?`, now, filePath,
	)
	return err
}

// GetForCleanup returns movies eligible for deletion.
func (d *DB) GetForCleanup(watchedAfterDays, staleAfterDays int) ([]*Movie, error) {
	rows, err := d.conn.Query(`
		SELECT id, letterboxd_id, title, year, status, magnet_link, torrent_hash,
		       file_path, file_size_mb, added_to_watchlist_at, queued_at, downloaded_at,
		       watched_at, last_accessed_at, resolve_retries, created_at, updated_at
		FROM movies
		WHERE
		  (status = 'watched'    AND watched_at    < datetime('now', '-' || ? || ' days'))
		  OR
		  (status = 'downloaded' AND downloaded_at < datetime('now', '-' || ? || ' days'))
		ORDER BY updated_at ASC`,
		watchedAfterDays, staleAfterDays,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMovies(rows)
}

// MarkDeleted marks a movie as deleted by ID.
func (d *DB) MarkDeleted(id int64) error {
	_, err := d.conn.Exec(`UPDATE movies SET status = 'deleted', file_path = NULL WHERE id = ?`, id)
	return err
}

// --- scan helpers ---

type scanner interface {
	Scan(dest ...any) error
}

func scanMovie(s scanner) (*Movie, error) {
	var m Movie
	var (
		magnetLink    sql.NullString
		torrentHash   sql.NullString
		filePath      sql.NullString
		fileSizeMB    sql.NullInt64
		queuedAt      sql.NullTime
		downloadedAt  sql.NullTime
		watchedAt     sql.NullTime
		lastAccessedAt sql.NullTime
	)
	err := s.Scan(
		&m.ID, &m.LetterboxdID, &m.Title, &m.Year, &m.Status,
		&magnetLink, &torrentHash, &filePath, &fileSizeMB,
		&m.AddedToWatchlistAt, &queuedAt, &downloadedAt, &watchedAt, &lastAccessedAt,
		&m.ResolveRetries, &m.CreatedAt, &m.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if magnetLink.Valid    { m.MagnetLink = magnetLink.String }
	if torrentHash.Valid   { m.TorrentHash = torrentHash.String }
	if filePath.Valid      { m.FilePath = filePath.String }
	if fileSizeMB.Valid    { m.FileSizeMB = fileSizeMB.Int64 }
	if queuedAt.Valid      { t := queuedAt.Time; m.QueuedAt = &t }
	if downloadedAt.Valid  { t := downloadedAt.Time; m.DownloadedAt = &t }
	if watchedAt.Valid     { t := watchedAt.Time; m.WatchedAt = &t }
	if lastAccessedAt.Valid { t := lastAccessedAt.Time; m.LastAccessedAt = &t }
	return &m, nil
}

func scanMovies(rows *sql.Rows) ([]*Movie, error) {
	var movies []*Movie
	for rows.Next() {
		m, err := scanMovie(rows)
		if err != nil {
			return nil, err
		}
		movies = append(movies, m)
	}
	return movies, rows.Err()
}
