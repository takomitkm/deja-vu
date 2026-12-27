package index

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// TestAutoClawIndexedEndToEnd builds the synthetic AutoClaw store from the
// checked-in SQL fixture and indexes it through the real registry.
func TestAutoClawIndexedEndToEnd(t *testing.T) {
	if !sources.SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	tmp := parityEnv(t, map[string]string{"DEJA_AUTOCLAW_ROOT": "autoclaw"})
	sql, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "registry", "autoclaw", "make_runtime.sql"))
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(tmp, "autoclaw", "accounts",
		"2f3cf10033b5a7454543191655ee4e63638054f200bd984615deb1bfdec12c23", "runtime", "runtime.sqlite")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	cmd.Stdin = strings.NewReader(string(sql))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create autoclaw fixture: %v: %s", err, out)
	}

	indexDir := filepath.Join(tmp, "autoclaw-index")
	parityPass(t, indexDir, false)
	metas := metaByKey(t, indexDir)
	alpha, ok := metas["autoclaw:sess-alpha"]
	if !ok {
		t.Fatalf("indexed metadata missing autoclaw:sess-alpha: %v", metas)
	}
	if alpha.Path != db {
		t.Fatalf("indexed path = %q, want %q", alpha.Path, db)
	}
	if _, ok := metas["autoclaw:sess-beta"]; !ok {
		t.Fatalf("indexed metadata missing autoclaw:sess-beta: %v", metas)
	}
	if _, ok := metas["autoclaw:sess-gone"]; ok {
		t.Fatal("deleted session sess-gone was indexed")
	}
}
