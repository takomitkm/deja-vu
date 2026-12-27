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
	db := autoclawIndexFixture(t, tmp)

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

// autoclawIndexFixture writes the synthetic AutoClaw store and returns its path.
// Everything in it is invented for the tests.
func autoclawIndexFixture(t *testing.T, tmp string) string {
	t.Helper()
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
	return db
}

// autoclawRecordCount is how many records the index holds for one session key.
func autoclawRecordCount(t *testing.T, dir string, key string) int {
	t.Helper()
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := recordsForKey(filepath.Join(dir, "records.bin"), tablesFromManifest(m), key)
	if err != nil {
		t.Fatal(err)
	}
	return len(rs)
}

// An AutoClaw account store is a database-backed store like any other, so the
// pass stamps it with a watermark, reads it from that watermark on the next
// pass, and takes back the sessions it touched whole. Without the stamp the
// store was read whole on every pass; without the whole-session read the
// turns a continued session already had were added to the ones held; without
// the store being known as a store the sessions nothing touched went with it.
func TestAutoClawStoreIsStampedAndSurvivesTheSecondPass(t *testing.T) {
	if !sources.SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	tmp := parityEnv(t, map[string]string{"DEJA_AUTOCLAW_ROOT": "autoclaw"})
	db := autoclawIndexFixture(t, tmp)
	// A session nothing touches again: it is read in the first pass and has to
	// still be there in the second, which reads the store from its watermark.
	paritySQL(t, db, `insert into work_sessions values
  ('sess-quiet', '2026-12-01T12:00:00.000Z', '2026-12-01T12:00:30.000Z', 'Synthetic quiet', '', null, 'owner-1', 'ws-1');
insert into neutral_session_entries values
  ('sess-quiet', 'run-q1:request', null, 1, 'run-q1', 'request',
   '{"data":{"text":"a synthetic session nobody touches again","effectivePrompt":"a synthetic session nobody touches again"}}', '2026-12-01T12:00:01.000Z');`)

	dir := filepath.Join(tmp, "autoclaw-index")
	parityPass(t, dir, true)
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Files[db].LastUpdated == 0 {
		t.Fatalf("the AutoClaw store was not stamped, so its since-the-watermark parser never runs")
	}
	alphaBefore := autoclawRecordCount(t, dir, "autoclaw:sess-alpha")
	betaBefore := autoclawRecordCount(t, dir, "autoclaw:sess-beta")
	quietBefore := autoclawRecordCount(t, dir, "autoclaw:sess-quiet")
	if alphaBefore == 0 || betaBefore == 0 || quietBefore == 0 {
		t.Fatalf("the fixture was not indexed: alpha %d records, beta %d records, quiet %d records",
			alphaBefore, betaBefore, quietBefore)
	}

	// Four ways the store can change: a session that gained a turn, a session
	// that arrived, a session whose metadata moved without a new entry — a
	// rename writes work_sessions.updated_at and no entry row at all — and a
	// turn that was rewritten in place: the row keeps its entry id and its
	// stamp but says something else now, so the arrival and the record the
	// index holds are not the same message.
	paritySQL(t, db, `insert into work_sessions values
  ('sess-gamma', '2026-12-03T09:00:00.000Z', '2026-12-03T09:00:05.000Z', 'Synthetic gamma', '', null, 'owner-1', 'ws-1');
insert into neutral_session_entries values
  ('sess-beta', 'run-b1:request:2', null, 8, 'run-b1', 'request',
   '{"data":{"text":"follow the synthetic thread","effectivePrompt":"follow the synthetic thread"}}', '2026-12-03T09:00:00.000Z'),
  ('sess-gamma', 'run-c1:request', null, 1, 'run-c1', 'request',
   '{"data":{"text":"a synthetic session that arrived","effectivePrompt":"a synthetic session that arrived"}}', '2026-12-03T09:00:01.000Z'),
  ('sess-gamma', 'run-c1:assistant', 'run-c1:request', 2, 'run-c1', 'assistant',
   '{"data":{"content":"Synthetic arrival acknowledged.","text":"Synthetic arrival acknowledged.","toolCalls":[]}}', '2026-12-03T09:00:02.000Z');
update neutral_session_entries set payload =
  '{"data":{"content":"Synthetic state is deterministic, revised.","text":"Synthetic state is deterministic, revised.","toolCalls":[],"model":{"model":"synthetic-model-beta"}}}'
  where session_id = 'sess-beta' and entry_id = 'run-b1:model:step:1:attempt:0:assistant';
update work_sessions set title = 'Renamed synthetic alpha', updated_at = '2026-12-03T08:00:00.000Z' where session_id = 'sess-alpha';`)

	parityPass(t, dir, false)
	metas := metaByKey(t, dir)
	alpha, ok := metas["autoclaw:sess-alpha"]
	if !ok {
		t.Fatalf("the renamed session fell out of the index: %v", metas)
	}
	if alpha.Title != "Renamed synthetic alpha" {
		t.Errorf("alpha title = %q, want the renamed title", alpha.Title)
	}
	if _, ok := metas["autoclaw:sess-gamma"]; !ok {
		t.Errorf("the session that arrived was not indexed: %v", metas)
	}
	// The sessions the store handed back whole replace what the index held for
	// them: the turn that arrived is counted once, and the turns the sessions
	// already had are still there.
	if got := autoclawRecordCount(t, dir, "autoclaw:sess-beta"); got != betaBefore+1 {
		t.Errorf("beta holds %d records after the second pass, want %d", got, betaBefore+1)
	}
	if got := autoclawRecordCount(t, dir, "autoclaw:sess-alpha"); got != alphaBefore {
		t.Errorf("alpha holds %d records after the second pass, want %d", got, alphaBefore)
	}
	// The session nothing touched is not handed back by a store read from its
	// watermark, so it has to survive on what the index already holds.
	if got := autoclawRecordCount(t, dir, "autoclaw:sess-quiet"); got != quietBefore {
		t.Errorf("the untouched session holds %d records after the second pass, want %d", got, quietBefore)
	}
	if _, ok := metas["autoclaw:sess-quiet"]; !ok {
		t.Errorf("the untouched session fell out of the index: %v", metas)
	}
}
