package retention

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// HistoryKeep is how long deletions and runs stay in the history.
const HistoryKeep = 180 * 24 * time.Hour

// MissingKeep is how long a mark whose VOD can't be found is kept.
const MissingKeep = 30 * 24 * time.Hour

const schemaVersion = 1

// Rule scopes.
const (
	ScopePlatform = "platform"
	ScopeStreamer = "streamer"
)

// Deletion states, in the order a deletion moves through them.
const (
	StatePlanned   = "planned"
	StateTrashing  = "trashing"
	StateTrashed   = "trashed"
	StateErasing   = "erasing"
	StateDeleted   = "deleted"
	StateSkipped   = "skipped"
	StateFailed    = "failed"
	StateReverted  = "reverted"
	StateAbandoned = "abandoned"
)

// Run states.
const (
	RunRunning     = "running"
	RunDone        = "done"
	RunPaused      = "paused"
	RunInterrupted = "interrupted"
)

// Key identifies a VOD for its marks: the session ID when the VOD has a
// vod.json, which survives moves and merges, else its folder.
func Key(sessionID, dir string) string {
	if sessionID != "" {
		return "s:" + sessionID
	}
	return "d:" + filepath.Clean(dir)
}

// Mark is what the user set on one VOD, and what the store last knew of it.
type Mark struct {
	Favorite     bool      `json:"favorite"`
	Protected    bool      `json:"protected"`
	FirstSeen    time.Time `json:"first_seen"`
	MissingSince time.Time `json:"missing_since,omitzero"`
	Dir          string    `json:"dir"`
	Root         string    `json:"root"`
	Platform     string    `json:"platform"`
	Username     string    `json:"username"`
	Start        time.Time `json:"start,omitzero"`
}

// Rule protects every VOD of a platform, or of one Streamer.
type Rule struct {
	Scope     string    `json:"scope"`
	Platform  string    `json:"platform"`
	Username  string    `json:"username,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func (r Rule) id() string { return r.Scope + "\x00" + r.Platform + "\x00" + r.Username }

// Seen is one listed VOD, as reported to the store after a scan.
type Seen struct {
	Key      string
	Dir      string
	Root     string
	Platform string
	Username string
	Start    time.Time
}

// Deletion is one row of the journal and history.
type Deletion struct {
	ID          int64     `json:"id"`
	RunID       int64     `json:"run_id,omitempty"`
	Cause       Reason    `json:"cause"`
	Summary     string    `json:"summary"`
	Source      string    `json:"source,omitempty"`
	Key         string    `json:"key"`
	Dir         string    `json:"dir"`
	Root        string    `json:"root"`
	Platform    string    `json:"platform"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name,omitempty"`
	Title       string    `json:"title,omitempty"`
	Start       time.Time `json:"start,omitzero"`
	DurationSec float64   `json:"duration_sec,omitempty"`
	Bytes       int64     `json:"bytes"`
	State       string    `json:"state"`
	TrashPath   string    `json:"-"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Run is one cleanup.
type Run struct {
	ID           int64     `json:"id"`
	Trigger      string    `json:"trigger"`
	Confirmed    bool      `json:"confirmed"`
	Policy       string    `json:"policy,omitempty"`
	State        string    `json:"state"`
	StartedAt    time.Time `json:"started_at"`
	FinishedAt   time.Time `json:"finished_at,omitzero"`
	Planned      int       `json:"planned"`
	Deleted      int       `json:"deleted"`
	Failed       int       `json:"failed"`
	Skipped      int       `json:"skipped"`
	PlannedBytes int64     `json:"planned_bytes"`
	FreedBytes   int64     `json:"freed_bytes"`
	Note         string    `json:"note,omitempty"`
}

// Store is vods.db: favorites, protection, first-seen times, folder sizes,
// and the deletion journal. Marks and rules are cached in memory, since every
// listing served reads them.
type Store struct {
	db *sql.DB

	mu       sync.RWMutex
	marks    map[string]Mark
	rules    map[string]Rule
	sizes    map[string]folderSize
	rev      int64
	onChange func()
}

type folderSize struct {
	mod   int64
	bytes int64
}

// Open opens or creates the store at path. created reports a new file, which
// the caller uses to notice a store reset while cleanup was on.
func Open(ctx context.Context, path string) (s *Store, created bool, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, false, fmt.Errorf("create database directory: %w", err)
	}
	if _, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
		created = true
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, false, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	// FULL rather than NORMAL: a journal entry has to survive a power cut that
	// lands between it and the rename it describes. Writes here are few.
	for _, q := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=FULL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			db.Close()
			return nil, false, fmt.Errorf("configure database: %w", err)
		}
	}
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, false, err
	}
	s = &Store{db: db}
	if err := s.load(ctx); err != nil {
		db.Close()
		return nil, false, err
	}
	if _, err := s.InstallationID(ctx); err != nil {
		db.Close()
		return nil, false, err
	}
	return s, created, nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	var v int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if v >= schemaVersion {
		return nil
	}
	schema := `
	CREATE TABLE IF NOT EXISTS meta (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	-- One row per VOD the recorder has listed: the user's marks, when it was
	-- first seen, and its last known place, for marks whose VOD is missing.
	CREATE TABLE IF NOT EXISTS vods (
		vod_key TEXT PRIMARY KEY,
		favorite_at INTEGER,
		protected_at INTEGER,
		first_seen_at INTEGER NOT NULL,
		dir TEXT NOT NULL DEFAULT '',
		root TEXT NOT NULL DEFAULT '',
		platform TEXT NOT NULL DEFAULT '',
		username TEXT NOT NULL DEFAULT '',
		start_at INTEGER NOT NULL DEFAULT 0,
		missing_since INTEGER
	);
	CREATE TABLE IF NOT EXISTS protection_rules (
		scope TEXT NOT NULL,
		platform TEXT NOT NULL,
		username TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		PRIMARY KEY (scope, platform, username)
	);
	-- Whole-folder sizes, valid while the folder's modification time holds.
	CREATE TABLE IF NOT EXISTS folder_sizes (
		dir TEXT PRIMARY KEY,
		mod_ns INTEGER NOT NULL,
		bytes INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS cleanup_runs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		trigger TEXT NOT NULL,
		confirmed INTEGER NOT NULL DEFAULT 0,
		policy TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL,
		started_at INTEGER NOT NULL,
		finished_at INTEGER,
		planned INTEGER NOT NULL DEFAULT 0,
		deleted INTEGER NOT NULL DEFAULT 0,
		failed INTEGER NOT NULL DEFAULT 0,
		skipped INTEGER NOT NULL DEFAULT 0,
		planned_bytes INTEGER NOT NULL DEFAULT 0,
		freed_bytes INTEGER NOT NULL DEFAULT 0,
		note TEXT NOT NULL DEFAULT ''
	);
	-- The journal: one row per deletion, by cleanup (run_id set) or by hand.
	-- state moves planned -> trashing -> trashed -> erasing -> deleted; the
	-- rename into the trash is the commit point.
	CREATE TABLE IF NOT EXISTS deletions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id INTEGER,
		cause TEXT NOT NULL,
		summary TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT '',
		vod_key TEXT NOT NULL DEFAULT '',
		dir TEXT NOT NULL,
		root TEXT NOT NULL DEFAULT '',
		platform TEXT NOT NULL DEFAULT '',
		username TEXT NOT NULL DEFAULT '',
		display_name TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		start_at INTEGER NOT NULL DEFAULT 0,
		duration_sec REAL NOT NULL DEFAULT 0,
		bytes INTEGER NOT NULL DEFAULT 0,
		state TEXT NOT NULL,
		trash_path TEXT NOT NULL DEFAULT '',
		error TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_deletions_created ON deletions(created_at);
	CREATE INDEX IF NOT EXISTS idx_deletions_state ON deletions(state);
	CREATE INDEX IF NOT EXISTS idx_deletions_run ON deletions(run_id);
	`
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", schemaVersion)); err != nil {
		return fmt.Errorf("set schema version: %w", err)
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// SetOnChange registers fn, called off-lock after any mark or rule changes.
func (s *Store) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Rev counts mark and rule changes since the store opened.
func (s *Store) Rev() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rev
}

func (s *Store) changed() {
	s.mu.Lock()
	s.rev++
	fn := s.onChange
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

func (s *Store) load(ctx context.Context) error {
	marks := make(map[string]Mark)
	rows, err := s.db.QueryContext(ctx, `SELECT vod_key, favorite_at, protected_at, first_seen_at,
		dir, root, platform, username, start_at, missing_since FROM vods`)
	if err != nil {
		return fmt.Errorf("load marks: %w", err)
	}
	for rows.Next() {
		var key string
		var fav, prot, missing sql.NullInt64
		var first, start int64
		var m Mark
		if err := rows.Scan(&key, &fav, &prot, &first, &m.Dir, &m.Root, &m.Platform, &m.Username, &start, &missing); err != nil {
			rows.Close()
			return fmt.Errorf("load marks: %w", err)
		}
		m.Favorite, m.Protected = fav.Valid, prot.Valid
		m.FirstSeen, m.Start, m.MissingSince = fromUnix(first), fromUnix(start), fromUnix(missing.Int64)
		marks[key] = m
	}
	rows.Close()

	rules := make(map[string]Rule)
	rows, err = s.db.QueryContext(ctx, `SELECT scope, platform, username, created_at FROM protection_rules`)
	if err != nil {
		return fmt.Errorf("load rules: %w", err)
	}
	for rows.Next() {
		var r Rule
		var at int64
		if err := rows.Scan(&r.Scope, &r.Platform, &r.Username, &at); err != nil {
			rows.Close()
			return fmt.Errorf("load rules: %w", err)
		}
		r.CreatedAt = fromUnix(at)
		rules[r.id()] = r
	}
	rows.Close()

	sizes := make(map[string]folderSize)
	rows, err = s.db.QueryContext(ctx, `SELECT dir, mod_ns, bytes FROM folder_sizes`)
	if err != nil {
		return fmt.Errorf("load folder sizes: %w", err)
	}
	for rows.Next() {
		var dir string
		var fs folderSize
		if err := rows.Scan(&dir, &fs.mod, &fs.bytes); err != nil {
			rows.Close()
			return fmt.Errorf("load folder sizes: %w", err)
		}
		sizes[dir] = fs
	}
	rows.Close()

	s.mu.Lock()
	s.marks, s.rules, s.sizes = marks, rules, sizes
	s.mu.Unlock()
	return nil
}

// Meta reads a value from the meta table, "" when unset.
func (s *Store) Meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetMeta writes a value to the meta table; "" deletes it.
func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	if value == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM meta WHERE key=?`, key)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value=excluded.value`,
		key, value)
	return err
}

// InstallationID is a random ID for this recorder's store, created on first
// use. It identifies the recorder in Archive folder claims.
func (s *Store) InstallationID(ctx context.Context) (string, error) {
	id, err := s.Meta(ctx, "installation_id")
	if err != nil || id != "" {
		return id, err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id = hex.EncodeToString(b)
	return id, s.SetMeta(ctx, "installation_id", id)
}

// Mark returns one VOD's marks.
func (s *Store) Mark(key string) (Mark, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m, ok := s.marks[key]
	return m, ok
}

// Marks returns a copy of every VOD's marks.
func (s *Store) Marks() map[string]Mark {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]Mark, len(s.marks))
	for k, v := range s.marks {
		out[k] = v
	}
	return out
}

// Rules returns every protection rule.
func (s *Store) Rules() []Rule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Rule, 0, len(s.rules))
	for _, r := range s.rules {
		out = append(out, r)
	}
	return out
}

// Sources lists what protects a VOD: its own rule, its Streamer's, its
// platform's, and its favorite when keepFavorites is on.
func (s *Store) Sources(key, platform, username string, keepFavorites bool) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []string
	m := s.marks[key]
	if m.Protected {
		out = append(out, SourceVOD)
	}
	if platform != "" && username != "" {
		if _, ok := s.rules[Rule{Scope: ScopeStreamer, Platform: platform, Username: username}.id()]; ok {
			out = append(out, SourceStreamer)
		}
	}
	if platform != "" {
		if _, ok := s.rules[Rule{Scope: ScopePlatform, Platform: platform}.id()]; ok {
			out = append(out, SourcePlatform)
		}
	}
	if keepFavorites && m.Favorite {
		out = append(out, SourceFavorite)
	}
	return out
}

// SetMarks sets or clears the favorite or protection mark on VODs. seen
// carries each VOD's identity, so a VOD marked before its first scan is still
// recorded with its place.
func (s *Store) SetMarks(ctx context.Context, vods []Seen, favorite, protected *bool, now time.Time) error {
	if len(vods) == 0 || (favorite == nil && protected == nil) {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, v := range vods {
		if _, err := tx.ExecContext(ctx, `INSERT INTO vods (vod_key, first_seen_at, dir, root, platform, username, start_at)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (vod_key) DO NOTHING`,
			v.Key, now.Unix(), v.Dir, v.Root, v.Platform, v.Username, unix(v.Start)); err != nil {
			return err
		}
		if favorite != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE vods SET favorite_at=? WHERE vod_key=?`,
				nullTime(*favorite, now), v.Key); err != nil {
				return err
			}
		}
		if protected != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE vods SET protected_at=? WHERE vod_key=?`,
				nullTime(*protected, now), v.Key); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.mu.Lock()
	for _, v := range vods {
		m, ok := s.marks[v.Key]
		if !ok {
			m = Mark{FirstSeen: now, Dir: v.Dir, Root: v.Root, Platform: v.Platform, Username: v.Username, Start: v.Start}
		}
		if favorite != nil {
			m.Favorite = *favorite
		}
		if protected != nil {
			m.Protected = *protected
		}
		s.marks[v.Key] = m
	}
	s.mu.Unlock()
	s.changed()
	return nil
}

func nullTime(on bool, now time.Time) any {
	if on {
		return now.Unix()
	}
	return nil
}

// SetRule adds or removes one protection rule. Removing a rule never touches
// another: a VOD's own protection outlives its Streamer's.
func (s *Store) SetRule(ctx context.Context, r Rule, on bool, now time.Time) error {
	r.Platform = strings.TrimSpace(r.Platform)
	r.Username = strings.TrimSpace(r.Username)
	switch {
	case r.Scope == ScopePlatform && r.Platform != "":
		r.Username = ""
	case r.Scope == ScopeStreamer && r.Platform != "" && r.Username != "":
	default:
		return fmt.Errorf("a rule needs a platform, and a username for a streamer")
	}
	if on {
		r.CreatedAt = now
		if _, err := s.db.ExecContext(ctx, `INSERT INTO protection_rules (scope, platform, username, created_at)
			VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, r.Scope, r.Platform, r.Username, now.Unix()); err != nil {
			return err
		}
	} else if _, err := s.db.ExecContext(ctx,
		`DELETE FROM protection_rules WHERE scope=? AND platform=? AND username=?`,
		r.Scope, r.Platform, r.Username); err != nil {
		return err
	}
	s.mu.Lock()
	if on {
		if _, ok := s.rules[r.id()]; !ok {
			s.rules[r.id()] = r
		}
	} else {
		delete(s.rules, r.id())
	}
	s.mu.Unlock()
	s.changed()
	return nil
}

// Forget removes a deleted VOD's own marks. Rules are never touched.
func (s *Store) Forget(ctx context.Context, key string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM vods WHERE vod_key=?`, key); err != nil {
		return err
	}
	s.mu.Lock()
	m, had := s.marks[key]
	delete(s.marks, key)
	s.mu.Unlock()
	if had && (m.Favorite || m.Protected) {
		s.changed()
	}
	return nil
}

// Observe records a listing: VODs seen for the first time get their
// first-seen time, moved ones their new place, and any that were missing are
// found again. Rows whose place hasn't changed are not rewritten.
func (s *Store) Observe(ctx context.Context, vods []Seen, now time.Time) error {
	s.mu.RLock()
	var todo []Seen
	for _, v := range vods {
		m, ok := s.marks[v.Key]
		if !ok || m.Dir != v.Dir || m.Root != v.Root || !m.MissingSince.IsZero() ||
			m.Platform != v.Platform || m.Username != v.Username {
			todo = append(todo, v)
		}
	}
	s.mu.RUnlock()
	if len(todo) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO vods (vod_key, first_seen_at, dir, root, platform, username, start_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (vod_key) DO UPDATE SET dir=excluded.dir, root=excluded.root,
			platform=excluded.platform, username=excluded.username, start_at=excluded.start_at,
			missing_since=NULL`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, v := range todo {
		if _, err := stmt.ExecContext(ctx, v.Key, now.Unix(), v.Dir, v.Root, v.Platform, v.Username, unix(v.Start)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.mu.Lock()
	for _, v := range todo {
		m, ok := s.marks[v.Key]
		if !ok {
			m.FirstSeen = now
		}
		m.Dir, m.Root, m.Platform, m.Username, m.Start = v.Dir, v.Root, v.Platform, v.Username, v.Start
		m.MissingSince = time.Time{}
		s.marks[v.Key] = m
	}
	s.mu.Unlock()
	return nil
}

// MarkMissing stamps marked VODs that a scan of a reachable root didn't find.
// Only rows carrying a mark matter; bare first-seen rows are dropped instead.
func (s *Store) MarkMissing(ctx context.Context, keys []string, now time.Time) error {
	if len(keys) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, k := range keys {
		if _, err := tx.ExecContext(ctx, `DELETE FROM vods WHERE vod_key=? AND favorite_at IS NULL AND protected_at IS NULL`, k); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE vods SET missing_since=? WHERE vod_key=? AND missing_since IS NULL`, now.Unix(), k); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.mu.Lock()
	for _, k := range keys {
		m, ok := s.marks[k]
		if !ok {
			continue
		}
		if !m.Favorite && !m.Protected {
			delete(s.marks, k)
			continue
		}
		if m.MissingSince.IsZero() {
			m.MissingSince = now
			s.marks[k] = m
		}
	}
	s.mu.Unlock()
	return nil
}

// PruneMissing removes marks whose VOD has been missing since before cutoff,
// returning what it removed for the history.
func (s *Store) PruneMissing(ctx context.Context, cutoff time.Time) ([]Mark, error) {
	s.mu.RLock()
	var keys []string
	var gone []Mark
	for k, m := range s.marks {
		if !m.MissingSince.IsZero() && m.MissingSince.Before(cutoff) {
			keys = append(keys, k)
			gone = append(gone, m)
		}
	}
	s.mu.RUnlock()
	for _, k := range keys {
		if err := s.Forget(ctx, k); err != nil {
			return nil, err
		}
	}
	return gone, nil
}

// FolderSize returns a folder's cached size if its modification time still
// matches.
func (s *Store) FolderSize(dir string, mod time.Time) (int64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fs, ok := s.sizes[dir]
	if !ok || fs.mod != mod.UnixNano() {
		return 0, false
	}
	return fs.bytes, true
}

// SetFolderSize caches a folder's size against its modification time.
func (s *Store) SetFolderSize(ctx context.Context, dir string, mod time.Time, bytes int64) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO folder_sizes (dir, mod_ns, bytes) VALUES (?, ?, ?)
		ON CONFLICT (dir) DO UPDATE SET mod_ns=excluded.mod_ns, bytes=excluded.bytes`,
		dir, mod.UnixNano(), bytes); err != nil {
		return err
	}
	s.mu.Lock()
	s.sizes[dir] = folderSize{mod: mod.UnixNano(), bytes: bytes}
	s.mu.Unlock()
	return nil
}

// DropFolderSizes forgets cached sizes for folders not in keep.
func (s *Store) DropFolderSizes(ctx context.Context, keep map[string]bool) error {
	s.mu.RLock()
	var drop []string
	for dir := range s.sizes {
		if !keep[dir] {
			drop = append(drop, dir)
		}
	}
	s.mu.RUnlock()
	for _, dir := range drop {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM folder_sizes WHERE dir=?`, dir); err != nil {
			return err
		}
		s.mu.Lock()
		delete(s.sizes, dir)
		s.mu.Unlock()
	}
	return nil
}

// InsertDeletion writes a new journal row and sets d.ID.
func (s *Store) InsertDeletion(ctx context.Context, d *Deletion) error {
	now := time.Now()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	d.UpdatedAt = now
	res, err := s.db.ExecContext(ctx, `INSERT INTO deletions (run_id, cause, summary, source, vod_key, dir,
		root, platform, username, display_name, title, start_at, duration_sec, bytes, state, trash_path, error,
		created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nullInt(d.RunID), string(d.Cause), d.Summary, d.Source, d.Key, d.Dir, d.Root, d.Platform, d.Username,
		d.DisplayName, d.Title, unix(d.Start), d.DurationSec, d.Bytes, d.State, d.TrashPath, d.Error,
		d.CreatedAt.Unix(), d.UpdatedAt.Unix())
	if err != nil {
		return err
	}
	d.ID, err = res.LastInsertId()
	return err
}

// UpdateDeletion moves a journal row to a new state.
func (s *Store) UpdateDeletion(ctx context.Context, d *Deletion) error {
	d.UpdatedAt = time.Now()
	_, err := s.db.ExecContext(ctx, `UPDATE deletions SET state=?, trash_path=?, error=?, bytes=?, updated_at=? WHERE id=?`,
		d.State, d.TrashPath, d.Error, d.Bytes, d.UpdatedAt.Unix(), d.ID)
	return err
}

func nullInt(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

const deletionCols = `id, COALESCE(run_id, 0), cause, summary, source, vod_key, dir, root, platform, username,
	display_name, title, start_at, duration_sec, bytes, state, trash_path, error, created_at, updated_at`

func scanDeletion(rows interface{ Scan(...any) error }) (Deletion, error) {
	var d Deletion
	var cause string
	var start, created, updated int64
	err := rows.Scan(&d.ID, &d.RunID, &cause, &d.Summary, &d.Source, &d.Key, &d.Dir, &d.Root, &d.Platform,
		&d.Username, &d.DisplayName, &d.Title, &start, &d.DurationSec, &d.Bytes, &d.State, &d.TrashPath,
		&d.Error, &created, &updated)
	d.Cause = Reason(cause)
	d.Start, d.CreatedAt, d.UpdatedAt = fromUnix(start), fromUnix(created), fromUnix(updated)
	return d, err
}

// Unsettled returns journal rows a crash may have left mid-way.
func (s *Store) Unsettled(ctx context.Context) ([]Deletion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deletionCols+` FROM deletions
		WHERE state IN (?, ?, ?, ?) ORDER BY id`, StatePlanned, StateTrashing, StateTrashed, StateErasing)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Deletion
	for rows.Next() {
		d, err := scanDeletion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// BeginRun writes a new run and sets r.ID.
func (s *Store) BeginRun(ctx context.Context, r *Run) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO cleanup_runs (trigger, confirmed, policy, state, started_at,
		planned, planned_bytes, note) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Trigger, r.Confirmed, r.Policy, r.State, r.StartedAt.Unix(), r.Planned, r.PlannedBytes, r.Note)
	if err != nil {
		return err
	}
	r.ID, err = res.LastInsertId()
	return err
}

// FinishRun writes a run's outcome.
func (s *Store) FinishRun(ctx context.Context, r *Run) error {
	if r.FinishedAt.IsZero() {
		r.FinishedAt = time.Now()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE cleanup_runs SET state=?, finished_at=?, planned=?, deleted=?,
		failed=?, skipped=?, planned_bytes=?, freed_bytes=?, note=? WHERE id=?`,
		r.State, r.FinishedAt.Unix(), r.Planned, r.Deleted, r.Failed, r.Skipped, r.PlannedBytes, r.FreedBytes,
		r.Note, r.ID)
	return err
}

const runCols = `id, trigger, confirmed, policy, state, started_at, COALESCE(finished_at, 0), planned, deleted,
	failed, skipped, planned_bytes, freed_bytes, note`

func scanRun(row interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var started, finished int64
	err := row.Scan(&r.ID, &r.Trigger, &r.Confirmed, &r.Policy, &r.State, &started, &finished, &r.Planned,
		&r.Deleted, &r.Failed, &r.Skipped, &r.PlannedBytes, &r.FreedBytes, &r.Note)
	r.StartedAt, r.FinishedAt = fromUnix(started), fromUnix(finished)
	return r, err
}

// RunsInState returns runs in the given state.
func (s *Store) RunsInState(ctx context.Context, state string) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runCols+` FROM cleanup_runs WHERE state=? ORDER BY id`, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RunCounts recounts a run's deletions by state.
func (s *Store) RunCounts(ctx context.Context, r *Run) error {
	rows, err := s.db.QueryContext(ctx, `SELECT state, COUNT(*), COALESCE(SUM(bytes), 0) FROM deletions
		WHERE run_id=? GROUP BY state`, r.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	r.Deleted, r.Failed, r.Skipped, r.FreedBytes = 0, 0, 0, 0
	for rows.Next() {
		var state string
		var n int
		var bytes int64
		if err := rows.Scan(&state, &n, &bytes); err != nil {
			return err
		}
		switch state {
		case StateDeleted:
			r.Deleted += n
			r.FreedBytes += bytes
		case StateFailed:
			r.Failed += n
		case StateSkipped, StateReverted, StateAbandoned:
			r.Skipped += n
		}
	}
	return rows.Err()
}

// LastRun returns the most recent finished cleanup, nil when there is none.
func (s *Store) LastRun(ctx context.Context) (*Run, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+runCols+` FROM cleanup_runs WHERE state != ?
		ORDER BY id DESC LIMIT 1`, RunRunning)
	r, err := scanRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// FreedSince totals the bytes cleanup freed since t.
func (s *Store) FreedSince(ctx context.Context, t time.Time) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(bytes), 0) FROM deletions
		WHERE state=? AND run_id IS NOT NULL AND updated_at >= ?`, StateDeleted, t.Unix()).Scan(&n)
	return n, err
}

// HistoryQuery selects a page of the history.
type HistoryQuery struct {
	Offset   int    `json:"offset"`
	Limit    int    `json:"limit"`
	Platform string `json:"platform,omitempty"`
	Username string `json:"username,omitempty"`
	RunID    int64  `json:"run_id,omitempty"`
	Since    int64  `json:"since,omitempty"` // unix seconds
}

// HistoryPage is one page of deletions, newest first, with the runs they
// belong to.
type HistoryPage struct {
	Deletions []Deletion `json:"deletions"`
	Runs      []Run      `json:"runs"`
	Total     int        `json:"total"`
}

// History pages through finished deletions (deleted, failed, external),
// newest first.
func (s *Store) History(ctx context.Context, q HistoryQuery) (HistoryPage, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 100
	}
	where := []string{`state IN (?, ?)`}
	args := []any{StateDeleted, StateFailed}
	if q.Platform != "" {
		where = append(where, `platform=?`)
		args = append(args, q.Platform)
	}
	if q.Username != "" {
		where = append(where, `username=?`)
		args = append(args, q.Username)
	}
	if q.RunID != 0 {
		where = append(where, `run_id=?`)
		args = append(args, q.RunID)
	}
	if q.Since != 0 {
		where = append(where, `created_at >= ?`)
		args = append(args, q.Since)
	}
	cond := strings.Join(where, " AND ")
	var page HistoryPage
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM deletions WHERE `+cond, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+deletionCols+` FROM deletions WHERE `+cond+
		` ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`, append(args, q.Limit, q.Offset)...)
	if err != nil {
		return page, err
	}
	runIDs := map[int64]bool{}
	for rows.Next() {
		d, err := scanDeletion(rows)
		if err != nil {
			rows.Close()
			return page, err
		}
		page.Deletions = append(page.Deletions, d)
		if d.RunID != 0 {
			runIDs[d.RunID] = true
		}
	}
	rows.Close()
	for id := range runIDs {
		r, err := scanRun(s.db.QueryRowContext(ctx, `SELECT `+runCols+` FROM cleanup_runs WHERE id=?`, id))
		if err == nil {
			page.Runs = append(page.Runs, r)
		}
	}
	if page.Deletions == nil {
		page.Deletions = []Deletion{}
	}
	if page.Runs == nil {
		page.Runs = []Run{}
	}
	return page, nil
}

// Prune drops history older than cutoff.
func (s *Store) Prune(ctx context.Context, cutoff time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM deletions WHERE created_at < ? AND state IN (?, ?, ?, ?, ?, ?)`,
		cutoff.Unix(), StateDeleted, StateFailed, StateSkipped, StateReverted, StateAbandoned, StatePlanned); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM cleanup_runs WHERE started_at < ? AND state != ?`,
		cutoff.Unix(), RunRunning)
	return err
}
