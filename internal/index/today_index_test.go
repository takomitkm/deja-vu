package index

import (
	"io"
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

// todayStoreCount is how many of the indexed rows belong to the Today store.
func todayStoreCount(t *testing.T, snap map[string]string) int {
	t.Helper()
	n := 0
	for k := range snap {
		if strings.HasPrefix(k, "today:") {
			n++
		}
	}
	return n
}

// todayLastMode names the mode the last completing pass recorded, so a test can
// say which branch of the replacement pass it just exercised (#5387).
func todayLastMode(t *testing.T, dir string) string {
	t.Helper()
	runs := ReadIndexRuns(dir)
	if len(runs) == 0 {
		t.Fatal("no pass recorded in the index runs ledger")
	}
	return runs[len(runs)-1].Mode
}

// todayStoreFiles is the store directory of a test's Today root.
func todayStoreFiles(t *testing.T, root string) string {
	t.Helper()
	return filepath.Join(root, "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb")
}

// A store read the pass had to give up says nothing for the store: the whole
// directory is filed under one path, so dropping its records on the mark alone
// emptied the index of a store that only went unread for this pass — 2 sessions
// to 0, and the rewrite never wrote anything back to replace them. The mark goes
// with the last file of the directory the pass abandons, so the store keeps what
// the index held and the next pass reads it again (#2025's trade is for a store
// read from its watermark, not one not read at all).
//
// The wipe is the rewrite branch's: an appending pass carries the store's records
// unexamined through the keyed suspects (keyed_carry.go). A replacement pass
// reaches that branch on its own when the dead bytes of the pass before it come
// to a quarter of the log (append_replace.go:58-68), which the first re-read here
// is what produces — no test-only control of the mode.
func TestTodayStoreSkippedReadKeepsStore(t *testing.T) {
	tmp := parityEnv(t, nil)
	root := filepath.Join(tmp, "today")
	t.Setenv("DEJA_TODAY_ROOT", root)
	dbDir := todayStoreFiles(t, root)
	base := filepath.Join("..", "..", "fixtures", "registry", "today", "http_today-desktop.localhost_0.indexeddb.leveldb")
	rev := filepath.Join("..", "..", "fixtures", "registry", "today-rev", "http_today-desktop.localhost_0.indexeddb.leveldb")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	indexDir := filepath.Join(tmp, "today-index")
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
	copyFixture(base, "000001.ldb")
	copyFixture(base, "CURRENT")
	parityPass(t, indexDir, false)
	if got := todayLastMode(t, indexDir); got != "rebuild" {
		t.Fatalf("cold pass mode = %q, want rebuild", got)
	}
	if got := len(sources.TodayFiles()); got != 1 {
		t.Fatalf("TodayFiles() = %d, want 1", got)
	}
	// A successful re-read: the store's records are replaced, and the pass
	// appended to the old log, leaving dead bytes for the next one to trip on.
	copyFixture(rev, "000002.log")
	parityPass(t, indexDir, false)
	if got := todayLastMode(t, indexDir); got != "replace-append" {
		t.Fatalf("second pass mode = %q, want replace-append", got)
	}
	before := paritySnapshot(t, indexDir)
	if got := todayStoreCount(t, before); got != 2 {
		t.Fatalf("store held %d sessions before the skipped read, want 2: %v", got, before)
	}
	// The store goes unread for this pass: a file whose read makes no progress
	// within the store budget is given up, and it is the only thing that changed.
	big := filepath.Join(dbDir, "000009.log")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", 64<<20)), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_STORE_TIMEOUT", "1ms")
	if err := Ensure(indexDir, "", false, io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_STORE_TIMEOUT", "0")
	if got := todayLastMode(t, indexDir); got != "replace-rewrite" {
		t.Fatalf("skipped pass mode = %q, want the rewrite branch the wipe belongs to", got)
	}
	after := paritySnapshot(t, indexDir)
	if got := todayStoreCount(t, after); got != 2 {
		t.Fatalf("a skipped store read emptied the index: %d sessions remain, want 2\nbefore: %v\nafter: %v", got, before, after)
	}
	for _, key := range []string{"today:conv-alpha-0001", "today:conv-beta-0002"} {
		if after[key] != before[key] {
			t.Errorf("the skipped pass changed %s:\nbefore: %s\nafter:  %s", key, before[key], after[key])
		}
	}
	// The abandoned file stays for the next pass to try again: once it can be
	// read, the store lands what it holds, the same as a rebuild.
	parityPass(t, indexDir, false)
	sameAsRebuild(t, indexDir)
}

// Two files of one store change together: a small one that reads and a huge one
// the pass gives up on. The map hands rp.changed over in a random order, so on
// some passes the small file is read first (the store is replaced from it) and on
// others the huge file stalls the directory first (both files are skipped and the
// store keeps what it held). Neither order may lose a session, and the next
// normal pass must land the store's own content — which is what a rebuild gives.
func TestTodayStorePartialSkipKeepsStoreInAnyOrder(t *testing.T) {
	base := filepath.Join("..", "..", "fixtures", "registry", "today", "http_today-desktop.localhost_0.indexeddb.leveldb")
	rev := filepath.Join("..", "..", "fixtures", "registry", "today-rev", "http_today-desktop.localhost_0.indexeddb.leveldb")
	kept, replaced := 0, 0
	for round := 0; round < 8; round++ {
		tmp := parityEnv(t, nil)
		root := filepath.Join(tmp, "today")
		t.Setenv("DEJA_TODAY_ROOT", root)
		dbDir := todayStoreFiles(t, root)
		if err := os.MkdirAll(dbDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, at := range []struct{ src, name string }{
			{base, "000001.ldb"}, {base, "CURRENT"},
		} {
			data, err := os.ReadFile(filepath.Join(at.src, at.name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dbDir, at.name), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		indexDir := filepath.Join(tmp, "today-index")
		parityPass(t, indexDir, false)
		if got := todayStoreCount(t, paritySnapshot(t, indexDir)); got != 2 {
			t.Fatalf("round %d: cold index holds %d store sessions, want 2", round, got)
		}
		// Both files change in the same pass: the small one (a rewritten WAL
		// layer) and a huge new one the store read budget gives up on.
		if err := os.WriteFile(filepath.Join(dbDir, "000009.log"), []byte(strings.Repeat("x", 64<<20)), 0o644); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(rev, "000002.log")); err != nil {
			t.Fatal(err)
		} else if err := os.WriteFile(filepath.Join(dbDir, "000002.log"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_STORE_TIMEOUT", "1ms")
		if err := Ensure(indexDir, "", false, io.Discard); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_STORE_TIMEOUT", "0")
		snap := paritySnapshot(t, indexDir)
		if got := todayStoreCount(t, snap); got != 2 {
			t.Fatalf("round %d: a partial skip left %d store sessions, want 2: %v", round, got, snap)
		}
		alpha := snap["today:conv-alpha-0001"]
		oldOpening := strings.Contains(alpha, "user|2026-10-21T09:36:47Z|synthetic user question")
		newOpening := strings.Contains(alpha, "user|2026-10-21T09:36:47Z|synthetic revised question")
		if !oldOpening && !newOpening {
			t.Fatalf("round %d: conv-alpha holds neither the kept nor the re-read opening:\n%s", round, alpha)
		}
		if newOpening {
			replaced++
		} else {
			kept++
		}
		if !strings.Contains(alpha, "user|2026-10-21T09:37:00Z|synthetic follow-up") {
			t.Fatalf("round %d: conv-alpha lost the follow-up turn to a partial skip:\n%s", round, alpha)
		}
		// The next normal pass lands the store's own content, the same as a rebuild.
		parityPass(t, indexDir, false)
		sameAsRebuild(t, indexDir)
		if got := todayStoreCount(t, paritySnapshot(t, indexDir)); got != 2 {
			t.Fatalf("round %d: the pass after the skip left %d store sessions, want 2", round, got)
		}
	}
	t.Logf("partial-skip orders seen: replaced=%d kept=%d", replaced, kept)
}

// The other half of the same mark: a store the pass did read still replaces what
// it held, in the rewrite branch and not only the append one. The dead bytes of
// the pass before force the rewrite, and a file leaving the store must still take
// the records only it held out of the index — a fix that only kept records alive
// would pass the test above and leave a store that never sheds what it dropped.
func TestTodayStoreRewritePassStillEliminates(t *testing.T) {
	tmp := parityEnv(t, nil)
	root := filepath.Join(tmp, "today")
	t.Setenv("DEJA_TODAY_ROOT", root)
	dbDir := todayStoreFiles(t, root)
	base := filepath.Join("..", "..", "fixtures", "registry", "today", "http_today-desktop.localhost_0.indexeddb.leveldb")
	rev := filepath.Join("..", "..", "fixtures", "registry", "today-rev", "http_today-desktop.localhost_0.indexeddb.leveldb")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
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
	copyFixture(base, "000001.ldb")
	copyFixture(base, "CURRENT")
	indexDir := filepath.Join(tmp, "today-index")
	parityPass(t, indexDir, false)
	// dead bytes of this append are what makes the next pass write the log anew.
	copyFixture(rev, "000002.log")
	parityPass(t, indexDir, false)
	if err := os.Remove(filepath.Join(dbDir, "000001.ldb")); err != nil {
		t.Fatal(err)
	}
	parityPass(t, indexDir, false)
	if got := todayLastMode(t, indexDir); got != "replace-rewrite" {
		t.Fatalf("removal pass mode = %q, want replace-rewrite", got)
	}
	snap := paritySnapshot(t, indexDir)
	alpha := snap["today:conv-alpha-0001"]
	if !strings.Contains(alpha, "synthetic revised question") {
		t.Fatalf("the rewrite pass did not write the store back whole:\n%s", alpha)
	}
	if strings.Contains(alpha, "synthetic follow-up") {
		t.Fatalf("the rewrite pass kept a turn only the removed file held:\n%s", alpha)
	}
	if got := snap["today:conv-beta-0002"]; got != "" {
		t.Fatalf("conv-beta survived the store losing its only record:\n%s", got)
	}
	sameAsRebuild(t, indexDir)
}
