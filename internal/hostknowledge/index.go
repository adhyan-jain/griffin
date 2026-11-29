package hostknowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	_ "modernc.org/sqlite"
)

// Snippet is one ranked FTS5 hit from knowledge.db.
type Snippet struct {
	Path    string  `json:"path"`
	Kind    string  `json:"kind"`
	Title   string  `json:"title"`
	Snippet string  `json:"snippet"`
	Score   float64 `json:"score"`
}

// WatchRoot describes a directory to index and watch for changes.
type WatchRoot struct {
	Dir  string
	Kind string
}

// Index is a local SQLite FTS5 knowledge base for offline search on the laptop host.
type Index struct {
	db *sql.DB
	mu sync.Mutex
}

// Open opens (or creates) the SQLite FTS5 database at dbPath.
func Open(dbPath string) (*Index, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			return nil, fmt.Errorf("mkdir knowledge db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single writer connection prevents SQLITE_BUSY under concurrent fsnotify events.
	db.SetMaxOpenConns(1)

	schema := `
	PRAGMA journal_mode=WAL;
	CREATE TABLE IF NOT EXISTS docs_meta (
		path TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		title TEXT NOT NULL,
		sha256 TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE VIRTUAL TABLE IF NOT EXISTS docs_fts USING fts5(
		path UNINDEXED,
		kind UNINDEXED,
		title,
		content,
		tokenize='porter unicode61'
	);`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init knowledge schema: %w", err)
	}
	return &Index{db: db}, nil
}

// Close closes the underlying SQLite database.
func (idx *Index) Close() error {
	if idx == nil || idx.db == nil {
		return nil
	}
	return idx.db.Close()
}

// IsExcludedPath returns true for vault directories, secrets, keys, and hidden VCS/build artifacts.
func IsExcludedPath(path string) bool {
	clean := filepath.ToSlash(filepath.Clean(path))
	lower := strings.ToLower(clean)
	segments := strings.Split(lower, "/")
	for _, seg := range segments {
		switch seg {
		case "vault", ".vault", ".git", "node_modules", "secrets", ".secrets", ".ssh", ".gnupg":
			return true
		}
		if strings.HasPrefix(seg, ".env") {
			return true
		}
	}
	ext := strings.ToLower(filepath.Ext(lower))
	switch ext {
	case ".enc", ".key", ".pem", ".p12", ".pfx", ".age":
		return true
	}
	base := filepath.Base(lower)
	if strings.Contains(base, "credentials") || strings.Contains(base, "secret") {
		return true
	}
	return false
}

// Upsert indexes or updates a document in knowledge.db, refusing excluded vault/secret paths.
func (idx *Index) Upsert(ctx context.Context, path, kind, title, content string) error {
	if IsExcludedPath(path) {
		return fmt.Errorf("refusing to index excluded path: %s", path)
	}
	cleanContent := strings.TrimSpace(content)
	if cleanContent == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(kind + "\n" + title + "\n" + cleanContent))
	hashHex := hex.EncodeToString(sum[:])

	idx.mu.Lock()
	defer idx.mu.Unlock()

	var prevHash string
	err := idx.db.QueryRowContext(ctx, `SELECT sha256 FROM docs_meta WHERE path = ?`, path).Scan(&prevHash)
	if err == nil && prevHash == hashHex {
		return nil // unchanged
	}

	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM docs_fts WHERE path = ?`, path); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO docs_fts (path, kind, title, content) VALUES (?, ?, ?, ?)`,
		path, kind, title, cleanContent); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO docs_meta (path, kind, title, sha256, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(path) DO UPDATE SET
			kind = excluded.kind,
			title = excluded.title,
			sha256 = excluded.sha256,
			updated_at = excluded.updated_at`,
		path, kind, title, hashHex, time.Now().UTC().Format(time.RFC3339),
	); err != nil {
		return err
	}
	return tx.Commit()
}

// Delete removes a document from the index.
func (idx *Index) Delete(ctx context.Context, path string) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM docs_fts WHERE path = ?`, path); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM docs_meta WHERE path = ?`, path); err != nil {
		return err
	}
	return tx.Commit()
}

// Search performs a ranked FTS5 search, returning at most k (<= 10) snippets.
func (idx *Index) Search(ctx context.Context, query string, k int) ([]Snippet, error) {
	q := sanitizeFTSQuery(query)
	if q == "" {
		return []Snippet{}, nil
	}
	if k <= 0 {
		k = 5
	}
	if k > 10 {
		k = 10
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	rows, err := idx.db.QueryContext(ctx, `
		SELECT path, kind, title, snippet(docs_fts, 3, '', '', '...', 24), -bm25(docs_fts) AS score
		FROM docs_fts
		WHERE docs_fts MATCH ?
		ORDER BY bm25(docs_fts) ASC
		LIMIT ?`, q, k)
	if err != nil {
		return nil, fmt.Errorf("fts5 search: %w", err)
	}
	defer rows.Close()

	var out []Snippet
	for rows.Next() {
		var s Snippet
		if err := rows.Scan(&s.Path, &s.Kind, &s.Title, &s.Snippet, &s.Score); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func sanitizeFTSQuery(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	tokens := make([]string, 0, len(fields))
	for _, f := range fields {
		var clean strings.Builder
		for _, r := range f {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
				clean.WriteRune(r)
			}
		}
		if clean.Len() > 0 {
			tokens = append(tokens, `"`+clean.String()+`"`)
		}
	}
	return strings.Join(tokens, " OR ")
}

// IndexFile reads a supported file (.md, .txt, .json, .pdf) and upserts it into the index.
func (idx *Index) IndexFile(ctx context.Context, path, kind string) error {
	if IsExcludedPath(path) {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(path))
	var text string
	switch ext {
	case ".md", ".txt", ".json", ".csv":
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(b) > 512*1024 {
			b = b[:512*1024]
		}
		text = string(b)
	case ".pdf":
		t, err := extractPDFText(ctx, path)
		if err != nil {
			return nil // unreadable/scanned PDF does not fail the walk
		}
		text = t
	default:
		return nil
	}
	return idx.Upsert(ctx, path, kind, filepath.Base(path), text)
}

// IndexDir recursively indexes all supported files under dir, skipping excluded vault/secret paths.
func (idx *Index) IndexDir(ctx context.Context, dir, kind string) error {
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return idx.IndexFile(ctx, dir, kind)
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if IsExcludedPath(p) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		return idx.IndexFile(ctx, p, kind)
	})
}

// Watch indexes all roots immediately and watches them with fsnotify + nightly reindex until ctx is cancelled.
func (idx *Index) Watch(ctx context.Context, roots []WatchRoot) error {
	for _, r := range roots {
		_ = idx.IndexDir(ctx, r.Dir, r.Kind)
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer watcher.Close()

	kindByDir := make(map[string]string)
	for _, r := range roots {
		if info, err := os.Stat(r.Dir); err == nil && info.IsDir() && !IsExcludedPath(r.Dir) {
			_ = watcher.Add(r.Dir)
			kindByDir[filepath.Clean(r.Dir)] = r.Kind
		}
	}

	nightly := time.NewTicker(24 * time.Hour)
	defer nightly.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-nightly.C:
			for _, r := range roots {
				_ = idx.IndexDir(ctx, r.Dir, r.Kind)
			}
		case ev, ok := <-watcher.Events:
			if !ok {
				return nil
			}
			if IsExcludedPath(ev.Name) {
				continue
			}
			kind := "note"
			for dir, k := range kindByDir {
				if strings.HasPrefix(filepath.Clean(ev.Name), dir) {
					kind = k
					break
				}
			}
			if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				_ = idx.Delete(ctx, ev.Name)
			} else if ev.Op&(fsnotify.Write|fsnotify.Create) != 0 {
				_ = idx.IndexFile(ctx, ev.Name, kind)
			}
		case <-watcher.Errors:
		}
	}
}

func extractPDFText(ctx context.Context, path string) (string, error) {
	if pdftotext, err := exec.LookPath("pdftotext"); err == nil {
		var out bytes.Buffer
		cmd := exec.CommandContext(ctx, pdftotext, "-q", path, "-")
		cmd.Stdout = &out
		if err := cmd.Run(); err == nil && strings.TrimSpace(out.String()) != "" {
			return out.String(), nil
		}
	}
	// Lightweight fallback: extract printable ASCII runs from uncompressed PDF streams.
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	var cur strings.Builder
	for _, c := range b {
		if c >= 32 && c <= 126 {
			cur.WriteByte(c)
		} else {
			if cur.Len() >= 5 {
				sb.WriteString(cur.String())
				sb.WriteByte(' ')
			}
			cur.Reset()
		}
	}
	if cur.Len() >= 5 {
		sb.WriteString(cur.String())
	}
	return sb.String(), nil
}
