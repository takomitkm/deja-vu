package index

import (
	"os"
	"path/filepath"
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
