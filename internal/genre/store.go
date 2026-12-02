package genre

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// File names inside the config directory. They are constants rather than options
// because the whole point of a fixed location is that a local script can find the
// table without asking the service.
const (
	// FileName is the live table.
	FileName = "genres.json"
	// PrevName is the previous generation, kept so a bad write is recoverable by
	// hand. Only one generation is kept; older history belongs in git.
	PrevName = "genres.prev.json"
	// CandidateName holds a refresh that failed the change thresholds. It is
	// never read by the service as the live table.
	CandidateName = "genres.candidate.json"
	// LockName guards the directory against two processes refreshing at once.
	LockName = "genres.lock"

	tmpPrefix = "genres.json.tmp."
)

// ErrUnknownSchema is returned when a file carries a schema version this binary
// does not understand. The caller must not overwrite such a file: a newer binary
// wrote it, and downgrading the on-disk shape would lose data.
var ErrUnknownSchema = errors.New("unknown genre table schema version")

// ErrCorrupt is returned when a file exists but cannot be used. The file is left
// untouched.
var ErrCorrupt = errors.New("genre table file is corrupt")

// Store reads and writes the table in a directory.
//
// Every write is atomic: the bytes go to a temporary file in the same directory,
// are flushed, and are renamed over the target. A crash therefore leaves either
// the old table or the new one, never a truncated one.
type Store struct {
	dir string
	// now is injectable so tests can exercise the stale-lock path.
	now func() time.Time
}

// NewStore returns a Store rooted at dir.
func NewStore(dir string) *Store {
	if strings.TrimSpace(dir) == "" {
		dir = "data"
	}
	return &Store{dir: dir, now: time.Now}
}

// Dir is the directory the store reads and writes.
func (s *Store) Dir() string { return s.dir }

// Path returns the absolute-ish path of a named file inside the config directory.
func (s *Store) Path(name string) string { return filepath.Join(s.dir, name) }

// Load reads the live table.
//
// A missing file is reported as (nil, nil): "no table yet" is a normal cold
// start, not an error. A file that exists but cannot be trusted is an error, so a
// caller never silently replaces data it failed to understand.
func (s *Store) Load() (*Table, error) {
	return s.LoadNamed(FileName)
}

// LoadCandidate reads the quarantined table, if any.
func (s *Store) LoadCandidate() (*Table, error) {
	t, err := s.LoadNamed(CandidateName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return t, err
}

// LoadNamed reads one table file by name.
func (s *Store) LoadNamed(name string) (*Table, error) {
	path := s.Path(name)
	blob, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	var probe struct {
		SchemaVersion int `json:"schema_version"`
	}
	if err := json.Unmarshal(blob, &probe); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, path, err)
	}
	if probe.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("%w: %s has version %d, this build understands %d",
			ErrUnknownSchema, path, probe.SchemaVersion, SchemaVersion)
	}

	var t Table
	if err := json.Unmarshal(blob, &t); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, path, err)
	}
	t.Normalize()
	if err := t.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, path, err)
	}
	return &t, nil
}

// Save writes the live table atomically, after moving the current one to
// PrevName.
func (s *Store) Save(t *Table) error {
	return s.SaveNamed(t, FileName, true)
}

// SaveCandidate writes a quarantined table. It never touches the live file and
// never rotates the previous generation.
func (s *Store) SaveCandidate(t *Table) error {
	return s.SaveNamed(t, CandidateName, false)
}

// SaveNamed writes t to name. When rotate is set and a live table already exists,
// it is copied to PrevName first.
//
// The digest is recomputed rather than trusted: a candidate file carries the
// digest of the content it was built from, and promoting it after any edit would
// otherwise leave a stale hash that no longer identifies the bytes on disk.
func (s *Store) SaveNamed(t *Table, name string, rotate bool) error {
	if t == nil {
		return errors.New("refusing to save a nil table")
	}
	t.Normalize()
	t.Seal()
	if err := t.Validate(); err != nil {
		return fmt.Errorf("refusing to save an invalid table: %w", err)
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("create config dir %s: %w", s.dir, err)
	}

	blob, err := marshalTable(t)
	if err != nil {
		return err
	}

	target := s.Path(name)
	if rotate {
		if err := s.rotate(target); err != nil {
			return err
		}
	}
	return s.writeAtomic(target, blob)
}

// marshalTable renders the canonical on-disk form: two-space indent, no HTML
// escaping (names contain full-width punctuation), trailing newline.
func marshalTable(t *Table) ([]byte, error) {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(t); err != nil {
		return nil, fmt.Errorf("encode table: %w", err)
	}
	return []byte(buf.String()), nil
}

// rotate copies the current live table to PrevName. A missing live file is fine.
func (s *Store) rotate(target string) error {
	blob, err := os.ReadFile(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read previous %s: %w", target, err)
	}
	prev := s.Path(PrevName)
	if err := s.writeAtomic(prev, blob); err != nil {
		return fmt.Errorf("keep previous generation: %w", err)
	}
	return nil
}

// writeAtomic writes blob to path through a temporary file and a rename.
func (s *Store) writeAtomic(path string, blob []byte) error {
	dir := filepath.Dir(path)
	tmp := filepath.Join(dir, tmpPrefix+strconv.Itoa(os.Getpid()))

	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", tmp, err)
	}
	if _, err := f.Write(blob); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	// Flush before the rename: a rename that lands before the data does would
	// leave an empty file behind on a power loss.
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("flush %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("close %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename %s: %w", path, err)
	}
	syncDir(dir)
	return nil
}

// syncDir flushes the directory entry itself, so the rename survives a crash.
// Failure is not fatal: not every filesystem supports it.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer d.Close()
	_ = d.Sync()
}

// CleanTemp removes temporary files left behind by a crashed write. It runs at
// startup and is best-effort.
func (s *Store) CleanTemp() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tmpPrefix) {
			_ = os.Remove(filepath.Join(s.dir, e.Name()))
		}
	}
}

// ── cross-process lock ──────────────────────────────────────────────────────

// ErrLocked is returned when another process holds the refresh lock.
var ErrLocked = errors.New("another genre refresh is in progress")

// lockStaleAfter is how old a lock file may be before it is assumed to belong to
// a crashed process. A real refresh of 39 pages at 2 requests/second finishes in
// well under a minute.
const lockStaleAfter = 5 * time.Minute

// Lock is an exclusive advisory lock on the config directory.
type Lock struct{ path string }

// AcquireLock takes the refresh lock.
//
// The lock is a file created with O_EXCL, which is atomic on every filesystem the
// service is likely to run on. A lock older than lockStaleAfter is presumed
// abandoned and replaced; that trades a rare double-refresh for never wedging the
// service on a stale file.
func (s *Store) AcquireLock() (*Lock, error) {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return nil, fmt.Errorf("create config dir %s: %w", s.dir, err)
	}
	path := s.Path(LockName)

	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			fmt.Fprintf(f, "pid=%d at=%s\n", os.Getpid(), s.now().UTC().Format(time.RFC3339))
			f.Close()
			return &Lock{path: path}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("create lock %s: %w", path, err)
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			// Vanished between the create and the stat: retry once.
			continue
		}
		if s.now().Sub(info.ModTime()) < lockStaleAfter {
			return nil, ErrLocked
		}
		_ = os.Remove(path)
	}
	return nil, ErrLocked
}

// Release removes the lock file.
func (l *Lock) Release() {
	if l == nil || l.path == "" {
		return
	}
	_ = os.Remove(l.path)
	l.path = ""
}
