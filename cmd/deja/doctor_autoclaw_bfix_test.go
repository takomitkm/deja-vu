package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// B-fix round (2026-12-29): doctor's AutoClaw row answered "does this store
// parse?" with the full reader — every payload row of every account across the
// pipe and JSON decoded — the cost that made opencode one probe eat 6.5 of an
// 8 second report on a multi-gigabyte store. The row must be answered by the
// newest probe instead: one conversation parsed, and the newest one, the same
// contract the goose, cursor and opencode rows hold.
func TestDoctorAutoClawProbeReadsOnlyTheNewestSession(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	db := filepath.Join(t.TempDir(), "runtime.sqlite")
	sql := `create table work_sessions (session_id text primary key, created_at text, updated_at text,
  title text, draft text default '', deleted_at text, owner_id text, workspace_id text);
create table work_runs (run_id text primary key, session_id text, status text, text text,
  accept_order integer, workspace_root text, created_at text, updated_at text);
create table work_workspace_folders (workspace_id text, folder_path text, is_primary integer,
  created_at text, updated_at text);
create table neutral_session_entries (session_id text, entry_id text, parent_entry_id text,
  session_seq integer, run_id text, entry_type text, payload text, committed_at text);
insert into work_sessions values ('older','2026-12-01T10:00:00.000Z','2026-12-01T10:00:30.000Z','Synthetic older','',null,'o','w1');
insert into work_sessions values ('newer','2026-12-02T11:00:00.000Z','2026-12-02T11:00:30.000Z','Synthetic newer','',null,'o','w1');
insert into work_workspace_folders values ('w1','/tmp/synthetic/work-older',1,'2026-12-01T10:00:00.000Z','2026-12-01T10:00:00.000Z');
insert into neutral_session_entries values ('older','o1',null,1,'r1','request','{"data":{"text":"synthetic older turn"}}','2026-12-01T10:00:01.000Z');
insert into neutral_session_entries values ('newer','n1',null,1,'r1','request','{"data":{"text":"synthetic newer turn"}}','2026-12-02T11:00:01.000Z');`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("seed: %v: %s", err, out)
	}
	for _, c := range doctorStoreChecks() {
		if c.name != "autoclaw" {
			continue
		}
		ss, err := c.parse(db)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(ss))
		for _, s := range ss {
			got = append(got, s.ID)
		}
		if len(ss) != 1 || ss[0].ID != "newer" {
			t.Fatalf("doctor's autoclaw probe returned %v, want only the newest session — the row must not read the whole store", got)
		}
		// The point of the check survives: a store that parses reports sessions.
		if len(ss[0].Messages) == 0 {
			t.Fatal("probe returned a session with no messages, doctor would call the store broken")
		}
		return
	}
	t.Fatal("no autoclaw entry in doctorStoreChecks at all")
}
