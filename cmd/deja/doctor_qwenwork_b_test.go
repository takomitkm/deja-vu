package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// qwenwork reads both of its SQLite stores through the sqlite3 CLI, so a
// machine without one must not be told its harness changed its format: the
// row says needs-sqlite3. Before qwenwork was listed in storeNeedsSQLite3 and
// SkipReason's switch, ParseQwenWorkDB returned (nil, nil) for the missing
// tool and the store read as parsed-zero/ok on a machine that had sessions to
// recall (#792, #794).
func TestDoctorQwenWorkStoreNeedsSQLite3(t *testing.T) {
	if !storeNeedsSQLite3("qwenwork") {
		t.Error("qwenwork reads agents.db and qwenwork.db through the sqlite3 CLI but is not listed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("DEJA_QWENWORK_ROOTS", filepath.Join(home, ".qwenworkcn"))
	t.Setenv("DEJA_QWENWORK_APPDATA", filepath.Join(home, "appdata"))
	t.Setenv("DEJA_STORES", "")

	db := filepath.Join(home, ".qwenworkcn", ".harness", "flash-cli", "qwenwork", "qwenwork.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(db, bytes64(), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	sources.ResetSQLite3Probe()
	t.Cleanup(sources.ResetSQLite3Probe)
	if sources.SQLite3Available() {
		t.Skip("sqlite3 still resolvable")
	}
	if got := sources.SkipReason("qwenwork"); got == "" {
		t.Fatal("SkipReason(qwenwork) silent with the store present and no CLI")
	}
	store, _ := inspectDoctorStore(doctorCheckNamed(t, "qwenwork"))
	if store.State != "needs-sqlite3" {
		t.Errorf("qwenwork without the sqlite3 CLI reports %q (skipped=%q), want needs-sqlite3", store.State, store.Skipped)
	}
	if !strings.Contains(store.Skipped, "sqlite3") {
		t.Errorf("skipped = %q, want it to name the CLI", store.Skipped)
	}
}

func bytes64() []byte { return []byte(strings.Repeat("x", 64)) }

// Doctor dispatches the qwenwork row's probe by store file name; the matcher
// and the listing claim a store ignoring ASCII case, so a copy someone
// renamed (QWENWORK.DB, Agents.db) must reach the SQLite reader, not fall
// through to the JSONL one, which would read a database as malformed text.
func TestDoctorQwenWorkProbeDispatchIgnoresStoreNameCase(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}
	dbDir := t.TempDir()
	seed := func(name, sql string) string {
		p := filepath.Join(dbDir, name)
		cmd := exec.CommandContext(t.Context(), "sqlite3", p)
		cmd.Stdin = strings.NewReader(sql)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("seed %s: %v: %s", name, err, out)
		}
		return p
	}
	dbName := seed("QWENWORK.DB", `create table session(id text primary key, project_id text, directory text, title text, model text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, data text);
create table part(id text primary key, message_id text, session_id text, time_created integer, data text);
insert into session values ('ses_case','global','C:/work/case','Case store','{}',1798079103050,1798079113856);
insert into message values ('m1','ses_case',1798079103145,'{"role":"user","time":{"created":1798079103145}}');
insert into part values ('p1','m1','ses_case',1798079103152,'{"type":"text","text":"Folded case turn."}');
`)
	agentsName := seed("Agents.db", `create table chats(id text primary key, name text, project_id text, created_at integer, updated_at integer, archived_at integer, worktree_path text, deleted_at integer);
create table sub_chats(id text primary key, name text, chat_id text, session_id text, mode text, messages text, created_at integer, updated_at integer, model_level text, ext text);
create table messages(id text primary key, message_id text, chat_id text, sub_chat_id text, sequence integer, role text, parts text, metadata text, searchable_text text, created_at integer, updated_at integer);
insert into chats values ('chat_case','Case agents','global',1798079103,1798079200,null,'C:/work/case',null);
insert into messages values ('ma1','msg-a1','chat_case','s1',1,'user','[{"type":"text","text":"Agents folded case."}]','{}','',1798079110,1798079110);
`)

	ss, err := parseDoctorQwenWork(dbName)
	if err != nil {
		t.Fatalf("QWENWORK.DB probe: err=%v, want the SQLite reader (a JSONL fall-through reads the database as malformed text)", err)
	}
	if len(ss) != 1 || ss[0].ID != "ses_case" {
		t.Fatalf("QWENWORK.DB probe = %+v, want ses_case", ss)
	}
	ss, err = parseDoctorQwenWork(agentsName)
	if err != nil {
		t.Fatalf("Agents.db probe: err=%v, want the agents reader", err)
	}
	if len(ss) != 1 || ss[0].ID != "chat_case" {
		t.Fatalf("Agents.db probe = %+v, want chat_case", ss)
	}
	// A plain transcript still takes the JSONL reader.
	jsonl := filepath.Join(dbDir, "session.jsonl")
	rec := `{"type":"user","sessionId":"jsonl-case","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Plain reader."},"message":{"role":"user","content":[]}}` + "\n"
	if err := os.WriteFile(jsonl, []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	if ss, err := parseDoctorQwenWork(jsonl); err != nil || len(ss) != 1 || ss[0].ID != "jsonl-case" {
		t.Fatalf("jsonl probe = %+v err=%v", ss, err)
	}
}
