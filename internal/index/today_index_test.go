package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// TestTodayStoreIsIndexedAndSearchable verifies the end-to-end discovery and
// indexing path for Today CN's Chromium IndexedDB LevelDB store. The fixture
// is copied from the synthetic conformance fixture, not from a real store.
func TestTodayStoreIsIndexedAndSearchable(t *testing.T) {
	tmp := parityEnv(t, nil)
	root := filepath.Join(tmp, "today")
	t.Setenv("DEJA_TODAY_ROOT", root)
	dbDir := filepath.Join(root, "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb")
	src := filepath.Join("..", "..", "fixtures", "registry", "today", "http_today-desktop.localhost_0.indexeddb.leveldb")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, e.Name()), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(sources.TodayFiles()); got != 1 {
		t.Fatalf("TodayFiles() = %d, want 1", got)
	}
	indexDir := filepath.Join(tmp, "today-index")
	parityPass(t, indexDir, false)
	meta := metaByKey(t, indexDir)
	if len(meta) != 2 {
		t.Fatalf("indexed %d sessions, want 2: %v", len(meta), meta)
	}
	alpha, ok := meta["today:conv-alpha-0001"]
	if !ok {
		t.Fatalf("indexed metadata missing today:conv-alpha-0001: %v", meta)
	}
	if alpha.Path != dbDir {
		t.Fatalf("indexed path = %q, want %q", alpha.Path, dbDir)
	}
	// A second incremental pass must not duplicate the store's sessions.
	parityPass(t, indexDir, false)
	if got := len(metaByKey(t, indexDir)); got != 2 {
		t.Fatalf("second pass indexed %d sessions, want 2", got)
	}
}

// The Today store is one directory of LevelDB files: a change to any file
// re-reads and replaces every session it holds. A grown/changed store must not
// be appended (which repeats messages) nor keep the turns a rewrite removed.
func TestTodayStoreSecondPassRewriteMatchesRebuild(t *testing.T) {
	tmp := parityEnv(t, nil)
	root := filepath.Join(tmp, "today")
	t.Setenv("DEJA_TODAY_ROOT", root)
	dbDir := filepath.Join(root, "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb")
	base := filepath.Join("..", "..", "fixtures", "registry", "today", "http_today-desktop.localhost_0.indexeddb.leveldb")
	rev := filepath.Join("..", "..", "fixtures", "registry", "today-rev", "http_today-desktop.localhost_0.indexeddb.leveldb")
	copyFixture := func(src, name string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyFixture(base, "000001.ldb")
	copyFixture(base, "CURRENT")
	indexDir := filepath.Join(tmp, "today-index")
	parityPass(t, indexDir, false)
	if got := len(metaByKey(t, indexDir)); got != 2 {
		t.Fatalf("first pass indexed %d sessions, want 2", got)
	}
	// A new WAL layer rewrites conv-alpha's opening message.
	copyFixture(rev, "000002.log")
	parityPass(t, indexDir, false)
	meta := metaByKey(t, indexDir)
	if len(meta) != 2 {
		t.Fatalf("second pass indexed %d sessions, want 2: %v", len(meta), meta)
	}
	if alpha := meta["today:conv-alpha-0001"]; alpha.Title != "synthetic revised question" {
		t.Fatalf("title = %q, want the rewritten opening message", alpha.Title)
	}
	alphaSnap := paritySnapshot(t, indexDir)["today:conv-alpha-0001"]
	if strings.Contains(alphaSnap, "synthetic user question") {
		t.Fatalf("second pass kept the stale old message:\n%s", alphaSnap)
	}
	if got := strings.Count(alphaSnap, "|synthetic revised question"); got != 1 {
		t.Fatalf("rewritten message appears %d times, want 1:\n%s", got, alphaSnap)
	}
	if got := strings.Count(alphaSnap, "user|") + strings.Count(alphaSnap, "assistant|"); got != 3 {
		t.Fatalf("conv-alpha has %d messages, want 3:\n%s", got, alphaSnap)
	}
	if betaSnap := paritySnapshot(t, indexDir)["today:conv-beta-0002"]; !strings.Contains(betaSnap, "synthetic other conversation") {
		t.Fatalf("untouched conversation lost its message:\n%s", betaSnap)
	}
	sameAsRebuild(t, indexDir)
}

// A file leaving the store is still the whole store read again: the old
// records are dropped under the directory and a sibling is read back, so the
// sessions the store still holds come through and the ones it lost go — the
// same shape a rebuild gives.
func TestTodayStoreFileRemovedRereadsSibling(t *testing.T) {
	tmp := parityEnv(t, nil)
	root := filepath.Join(tmp, "today")
	t.Setenv("DEJA_TODAY_ROOT", root)
	dbDir := filepath.Join(root, "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb")
	rev := filepath.Join("..", "..", "fixtures", "registry", "today-rev", "http_today-desktop.localhost_0.indexeddb.leveldb")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"000001.ldb", "000002.log", "CURRENT"} {
		data, err := os.ReadFile(filepath.Join(rev, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dbDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	indexDir := filepath.Join(tmp, "today-index")
	parityPass(t, indexDir, false)
	if got := len(metaByKey(t, indexDir)); got != 2 {
		t.Fatalf("first pass indexed %d sessions, want 2", got)
	}
	// LevelDB compaction drops an SSTable the WAL now covers: conv-alpha's
	// opening turn lives in the .log, conv-beta's only in the .ldb.
	if err := os.Remove(filepath.Join(dbDir, "000001.ldb")); err != nil {
		t.Fatal(err)
	}
	parityPass(t, indexDir, false)
	snap := paritySnapshot(t, indexDir)
	alpha := snap["today:conv-alpha-0001"]
	if alpha == "" {
		t.Fatalf("store lost conv-alpha, which the sibling .log still holds: %v", snap)
	}
	if !strings.Contains(alpha, "synthetic revised question") {
		t.Fatalf("conv-alpha lost its surviving turn:\n%s", alpha)
	}
	if strings.Contains(alpha, "synthetic follow-up") {
		t.Fatalf("conv-alpha kept a turn only the removed .ldb held:\n%s", alpha)
	}
	if got := snap["today:conv-beta-0002"]; got != "" {
		t.Fatalf("conv-beta survived the store losing its only record:\n%s", got)
	}
	sameAsRebuild(t, indexDir)
}

func TestTodayKindNeverTakesAppendPath(t *testing.T) {
	tmp := parityEnv(t, nil)
	root := filepath.Join(tmp, "today")
	t.Setenv("DEJA_TODAY_ROOT", root)
	dbDir := filepath.Join(root, "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(dbDir, "000001.ldb")
	newFile := filepath.Join(dbDir, "000002.log")
	if err := os.WriteFile(oldFile, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A new file in the store is the whole store read again, not a transcript
	// that can be appended to what the index already holds.
	if canAppendIncremental(map[string]FileState{newFile: {Path: newFile, Size: 16}}, map[string]FileState{}) {
		t.Fatal("canAppendIncremental accepted a new Today store file")
	}
	// A grown .log/.ldb is re-read whole and replaces the store's sessions.
	of := FileState{Path: oldFile, Size: 10, SafeSize: 10}
	grown := FileState{Path: oldFile, Size: 20, SafeSize: 10}
	if canAppendIncremental(map[string]FileState{oldFile: grown}, map[string]FileState{oldFile: of}) {
		t.Fatal("canAppendIncremental accepted a grown Today store file")
	}
}
