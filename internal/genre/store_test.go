package genre

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newTempStore(t *testing.T) *Store {
	t.Helper()
	return NewStore(t.TempDir())
}

func TestStoreRoundTrip(t *testing.T) {
	s := newTempStore(t)
	want := sampleTable()

	if err := s.Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got == nil {
		t.Fatalf("Load returned nil for a saved table")
	}
	if got.Digest != want.Digest {
		t.Errorf("digest = %q, want %q", got.Digest, want.Digest)
	}
	if len(got.Items) != len(want.Items) {
		t.Fatalf("items = %d, want %d", len(got.Items), len(want.Items))
	}
	if got.Items[0].Names[LocaleZH] != want.Items[0].Names[LocaleZH] {
		t.Errorf("names did not survive the round trip")
	}
}

// A missing file is a cold start, not an error.
func TestStoreLoadMissingIsNotAnError(t *testing.T) {
	s := newTempStore(t)
	tbl, err := s.Load()
	if err != nil {
		t.Fatalf("Load on an empty directory: %v", err)
	}
	if tbl != nil {
		t.Errorf("expected nil table, got %d items", len(tbl.Items))
	}
}

func TestStoreSaveIsValidJSON(t *testing.T) {
	s := newTempStore(t)
	if err := s.Save(sampleTable()); err != nil {
		t.Fatalf("Save: %v", err)
	}
	blob, err := os.ReadFile(s.Path(FileName))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	var probe map[string]any
	if err := json.Unmarshal(blob, &probe); err != nil {
		t.Fatalf("saved file is not JSON: %v", err)
	}
	// Full-width names must not be escaped; the file is meant to be human
	// readable and diffable.
	if !strings.Contains(string(blob), "学校/学園") {
		t.Errorf("names should be written as UTF-8, not \\u escapes")
	}
	if !strings.HasSuffix(string(blob), "\n") {
		t.Errorf("the file should end with a newline")
	}
}

// A file written by a newer binary must not be downgraded.
func TestStoreRefusesUnknownSchema(t *testing.T) {
	s := newTempStore(t)
	path := s.Path(FileName)
	body := `{"schema_version": 99, "items": [{"code":"001"}]}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	_, err := s.Load()
	if !errors.Is(err, ErrUnknownSchema) {
		t.Fatalf("error = %v, want ErrUnknownSchema", err)
	}

	// The file must be byte-identical afterwards: a failed load never rewrites.
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(after) != body {
		t.Errorf("the file was modified by a failed load")
	}
}

func TestStoreRefusesCorruptFile(t *testing.T) {
	s := newTempStore(t)
	path := s.Path(FileName)
	body := `{"schema_version": 1, "items": [ this is not json`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	_, err := s.Load()
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("error = %v, want ErrCorrupt", err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != body {
		t.Errorf("a corrupt file must be left untouched")
	}
}

// A structurally valid file whose content violates an invariant is also refused,
// because the invariants are what the rest of the package relies on.
func TestStoreRefusesInvalidTable(t *testing.T) {
	s := newTempStore(t)
	tbl := sampleTable()
	tbl.Items[0].Names[LocaleJA] = "ASMR (9,556)" // a count leaked into a name
	blob, err := json.Marshal(tbl)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	path := s.Path(FileName)
	if err := os.WriteFile(path, blob, 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if _, err := s.Load(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("error = %v, want ErrCorrupt", err)
	}
}

func TestStoreSaveRefusesInvalidTable(t *testing.T) {
	s := newTempStore(t)
	tbl := sampleTable()
	tbl.Items = nil
	if err := s.Save(tbl); err == nil {
		t.Fatalf("expected Save to refuse an empty table")
	}
	if _, err := os.Stat(s.Path(FileName)); !os.IsNotExist(err) {
		t.Errorf("a refused save must not create the file")
	}
}

// Saving keeps exactly one previous generation, so a bad write is recoverable.
func TestStoreRotatesPreviousGeneration(t *testing.T) {
	s := newTempStore(t)

	first := sampleTable()
	first.Items[0].Names[LocaleJA] = "第一世代"
	first.Seal()
	if err := s.Save(first); err != nil {
		t.Fatalf("first save: %v", err)
	}
	if _, err := os.Stat(s.Path(PrevName)); !os.IsNotExist(err) {
		t.Fatalf("the first save must not create a previous generation")
	}

	second := sampleTable()
	second.Items[0].Names[LocaleJA] = "第二世代"
	second.Seal()
	if err := s.Save(second); err != nil {
		t.Fatalf("second save: %v", err)
	}

	prev, err := s.LoadNamed(PrevName)
	if err != nil {
		t.Fatalf("load previous: %v", err)
	}
	if prev == nil {
		t.Fatalf("previous generation missing")
	}
	if got := prev.Items[0].Names[LocaleJA]; got != "第一世代" {
		t.Errorf("previous generation = %q, want the first save", got)
	}

	live, _ := s.Load()
	if got := live.Items[0].Names[LocaleJA]; got != "第二世代" {
		t.Errorf("live table = %q, want the second save", got)
	}
}

func TestStoreCandidateIsSeparate(t *testing.T) {
	s := newTempStore(t)
	if err := s.Save(sampleTable()); err != nil {
		t.Fatalf("save live: %v", err)
	}
	liveBefore, _ := os.ReadFile(s.Path(FileName))

	cand := sampleTable()
	cand.Items[0].Names[LocaleJA] = "候補"
	cand.Seal()
	if err := s.SaveCandidate(cand); err != nil {
		t.Fatalf("save candidate: %v", err)
	}

	liveAfter, _ := os.ReadFile(s.Path(FileName))
	if string(liveBefore) != string(liveAfter) {
		t.Errorf("writing a candidate must not touch the live table")
	}
	got, err := s.LoadCandidate()
	if err != nil {
		t.Fatalf("load candidate: %v", err)
	}
	if got.Items[0].Names[LocaleJA] != "候補" {
		t.Errorf("candidate = %q", got.Items[0].Names[LocaleJA])
	}
	// A candidate never rotates the previous generation.
	if _, err := os.Stat(s.Path(PrevName)); !os.IsNotExist(err) {
		t.Errorf("writing a candidate must not rotate the previous generation")
	}
}

func TestStoreLoadCandidateMissing(t *testing.T) {
	s := newTempStore(t)
	tbl, err := s.LoadCandidate()
	if err != nil {
		t.Fatalf("LoadCandidate: %v", err)
	}
	if tbl != nil {
		t.Errorf("expected nil candidate")
	}
}

// A failed write must leave both the live table and the previous generation
// intact. This simulates the failure by making the config directory read-only
// mid-flight, which is the closest portable approximation.
func TestStoreFailedWriteKeepsPrevious(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	s := newTempStore(t)
	first := sampleTable()
	if err := s.Save(first); err != nil {
		t.Fatalf("first save: %v", err)
	}
	liveBefore, _ := os.ReadFile(s.Path(FileName))

	// Remove write permission on the directory so the temporary file cannot be
	// created.
	if err := os.Chmod(s.Dir(), 0o555); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.Dir(), 0o755) })

	second := sampleTable()
	second.Items[0].Names[LocaleJA] = "消えては困る"
	second.Seal()
	if err := s.Save(second); err == nil {
		t.Fatalf("expected the save to fail on a read-only directory")
	}

	liveAfter, err := os.ReadFile(s.Path(FileName))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(liveBefore) != string(liveAfter) {
		t.Errorf("a failed save must leave the live table untouched")
	}
	// No stray temp files either.
	entries, _ := os.ReadDir(s.Dir())
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tmpPrefix) {
			t.Errorf("leftover temporary file %q", e.Name())
		}
	}
}

func TestStoreCleanTemp(t *testing.T) {
	s := newTempStore(t)
	if err := os.MkdirAll(s.Dir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	stray := filepath.Join(s.Dir(), tmpPrefix+"999")
	if err := os.WriteFile(stray, []byte("half written"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	s.CleanTemp()
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Errorf("CleanTemp left the stray file behind")
	}
}

// ── lock ────────────────────────────────────────────────────────────────────

func TestLockIsExclusive(t *testing.T) {
	s := newTempStore(t)
	first, err := s.AcquireLock()
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	if _, err := s.AcquireLock(); !errors.Is(err, ErrLocked) {
		t.Fatalf("second AcquireLock error = %v, want ErrLocked", err)
	}
	first.Release()

	again, err := s.AcquireLock()
	if err != nil {
		t.Fatalf("AcquireLock after release: %v", err)
	}
	again.Release()
}

func TestLockStaleIsReclaimed(t *testing.T) {
	s := newTempStore(t)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	lock, err := s.AcquireLock()
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	// Simulate a crashed process: the lock file is older than the stale window.
	old := now.Add(-lockStaleAfter - time.Minute)
	if err := os.Chtimes(s.Path(LockName), old, old); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	_ = lock

	reclaimed, err := s.AcquireLock()
	if err != nil {
		t.Fatalf("a stale lock should be reclaimed: %v", err)
	}
	reclaimed.Release()
}

// A candidate is written with the digest of the content it was built from, but
// promoting it after any edit must not leave a stale hash behind.
func TestStoreSaveRecomputesDigest(t *testing.T) {
	s := newTempStore(t)
	tbl := sampleTable()
	tbl.Digest = "sha256:stale-do-not-trust"
	tbl.Items[0].Names[LocaleJA] = "変更後"

	if err := s.Save(tbl); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Digest == "sha256:stale-do-not-trust" {
		t.Errorf("the stale digest was written to disk")
	}
	if got.Digest != got.ComputeDigest() {
		t.Errorf("the stored digest does not match the stored content")
	}
}
