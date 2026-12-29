package sources

import (
	"path/filepath"
	"strings"
	"testing"
)

// The store names Qwen Work's files carry on disk are matched ignoring ASCII
// case, like ingestio.HasExt and the ToLower dispatch index's attribution
// rank already does: NTFS hands a walk back the file's real spelling, so an
// importer or a person who renamed a copy (QWENWORK.DB, Agents.db) must not
// silently lose its sessions from the registry's claim, from the listing, or
// from doctor's parse dispatch.
func TestQwenWorkStoreNamesMatchIgnoringCase(t *testing.T) {
	home := qwenWorkEnv(t)

	// Matchers: the odd spelling claims, and a foreign base name still does not.
	dbUpper := filepath.Join(home, ".qwenworkcn", ".harness", "flash-cli", "qwenwork", "QWENWORK.DB")
	agentsMixed := filepath.Join(home, "appdata", "QwenWorkCN", "data", "Agents.db")
	if !QwenWorkDBMatch(dbUpper) {
		t.Errorf("QwenWorkDBMatch(%q) = false, want case-insensitive claim", dbUpper)
	}
	if !QwenWorkAgentsMatch(agentsMixed) {
		t.Errorf("QwenWorkAgentsMatch(%q) = false, want case-insensitive claim", agentsMixed)
	}
	// A differently-named file under the same dirs stays unclaimed: folding the
	// case of agents.db must not widen it to every *.db.
	other := filepath.Join(home, "appdata", "QwenWorkCN", "data", "other.db")
	if QwenWorkAgentsMatch(other) || QwenWorkDBMatch(other) {
		t.Errorf("other.db claimed by a folded matcher: agents=%v db=%v",
			QwenWorkAgentsMatch(other), QwenWorkDBMatch(other))
	}
	// The two stores' names must not fold into each other.
	if QwenWorkDBMatch(agentsMixed) || QwenWorkAgentsMatch(dbUpper) {
		t.Fatal("qwenwork.db and agents.db matchers overlap after folding")
	}

	// Listing: the store is named once, resolving to the file that is on disk.
	// The spelling the listing returns is the requested one when the filesystem
	// answers a case-insensitive exact stat (NTFS hands back qwenwork.db for a
	// QWENWORK.DB on disk) and the real on-disk spelling where the case-sensitive
	// fallback had to read the directory (POSIX) — both name the same store, so
	// the assertion folds case rather than demanding one platform's answer.
	writeQwenWorkFile(t, dbUpper, "SQLite format 3\x00")
	found := false
	for _, p := range QwenWorkDBs() {
		if strings.EqualFold(p, dbUpper) {
			found = true
		}
	}
	if !found {
		t.Errorf("QwenWorkDBs() = %v, want it to list %s", QwenWorkDBs(), dbUpper)
	}
	writeQwenWorkFile(t, agentsMixed, "SQLite format 3\x00")
	found = false
	for _, p := range QwenWorkAgentsDBs() {
		if strings.EqualFold(p, agentsMixed) {
			found = true
		}
	}
	if !found {
		t.Errorf("QwenWorkAgentsDBs() = %v, want it to list %s", QwenWorkAgentsDBs(), agentsMixed)
	}

	// The v2 identity glob: the store name folds there too.
	ident := filepath.Join(home, ".qwenworkcn", "v2", "1", "identities", "id-a", "qwapp", "qwenwork.DB")
	writeQwenWorkFile(t, ident, "SQLite format 3\x00")
	found = false
	for _, p := range QwenWorkDBs() {
		if strings.EqualFold(p, ident) {
			found = true
		}
	}
	if !found {
		t.Errorf("QwenWorkDBs() = %v, want the v2 identity copy %s", QwenWorkDBs(), ident)
	}
}

// With the store present and no sqlite3 on PATH, the skip reason exists to
// say so: before qwenwork was listed in SkipReason's switch, ParseQwenWorkDB
// returned (nil, nil) and the harness read as an empty history (#794).
func TestQwenWorkSkipReasonNamesTheMissingTool(t *testing.T) {
	home := qwenWorkEnv(t)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("PATH", t.TempDir())
	ResetSQLite3Probe()
	t.Cleanup(ResetSQLite3Probe)
	if SQLite3Available() {
		t.Skip("sqlite3 still resolvable")
	}

	// Nothing on disk: no note about a tool nobody needs.
	if got := SkipReason("qwenwork"); got != "" {
		t.Errorf("qwenwork with no store: %q, want no note", got)
	}
	// Only the gen1 JSONL: it reads without sqlite3, so still nothing to
	// explain — the Kilo and Kiro rule (#3643, #4300).
	writeQwenWorkFile(t, filepath.Join(home, ".qwenworkcn", "projects", "slug", "a.jsonl"), `{}`)
	if got := SkipReason("qwenwork"); got != "" {
		t.Errorf("qwenwork with JSONL only: %q, want no note", got)
	}
	// The flash-cli mirror appears: the store that needs the tool is there.
	writeQwenWorkFile(t, filepath.Join(home, ".qwenworkcn", ".harness", "flash-cli", "qwenwork", "qwenwork.db"),
		"SQLite format 3\x00")
	if got := SkipReason("qwenwork"); got != SQLite3NotFound {
		t.Errorf("qwenwork with qwenwork.db and no CLI: %q, want %q", got, SQLite3NotFound)
	}
}

// The agents.db store alone has the same effect.
func TestQwenWorkSkipReasonForAgentsStoreAlone(t *testing.T) {
	home := qwenWorkEnv(t)
	t.Setenv("PATH", t.TempDir())
	ResetSQLite3Probe()
	t.Cleanup(ResetSQLite3Probe)
	if SQLite3Available() {
		t.Skip("sqlite3 still resolvable")
	}
	writeQwenWorkFile(t, filepath.Join(home, "appdata", "QwenWorkCN", "data", "agents.db"), "SQLite format 3\x00")
	if got := SkipReason("qwenwork"); got != SQLite3NotFound {
		t.Errorf("qwenwork with agents.db and no CLI: %q, want %q", got, SQLite3NotFound)
	}
}

// Doctor's health probe asks one question of a store — does it parse into
// sessions — and must answer it without reading the whole database: on the
// multi-GB mirrors Qwen Work accumulates this was a full store read on every
// `deja index` (the shape #4272 closed for other harnesses; opencode and
// goose narrow to the newest session in SQL). The store here holds three
// sessions a whole read would decode; the probe must decode only the newest
// one's rows — and when the newest session holds no prose, it walks to the
// next candidate rather than reporting the store empty (#4151).
func TestQwenWorkNewestProbeReadsOneSessionNotTheStore(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(t.TempDir(), "qwenwork.db")
	// ses_top is newest but its only part is a tool call — no prose, parses
	// to nothing; ses_mid is the newest with prose; ses_old is older still.
	sql := `create table session(id text primary key, project_id text, directory text, title text, model text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, data text);
create table part(id text primary key, message_id text, session_id text, time_created integer, data text);
insert into session values ('ses_old','global','C:/work/a','Old chat','{}',1798079103050,1798079103950);
insert into message values ('o1','ses_old',1798079103145,'{"role":"user","time":{"created":1798079103145}}');
insert into part values ('op1','o1','ses_old',1798079103152,'{"type":"text","text":"Old turn one."}');
insert into message values ('o2','ses_old',1798079103246,'{"role":"assistant","time":{"created":1798079103246}}');
insert into part values ('op2','o2','ses_old',1798079103250,'{"type":"text","text":"Old turn two."}');
insert into message values ('o3','ses_old',1798079103347,'{"role":"user","time":{"created":1798079103347}}');
insert into part values ('op3','o3','ses_old',1798079103350,'{"type":"text","text":"Old turn three."}');
insert into session values ('ses_mid','global','C:/work/b','Middle chat','{}',1798079104050,1798079104950);
insert into message values ('b1','ses_mid',1798079104145,'{"role":"user","time":{"created":1798079104145}}');
insert into part values ('bp1','b1','ses_mid',1798079104152,'{"type":"text","text":"Middle turn."}');
insert into session values ('ses_top','global','C:/work/c','Top chat','{}',1798079105050,1798079105950);
insert into message values ('t1','ses_top',1798079105145,'{"role":"user","time":{"created":1798079105145}}');
insert into part values ('tp1','t1','ses_top',1798079105152,'{"type":"tool","callID":"c1","tool":"bash","state":{"status":"completed"}}');
`
	runSQLiteScript(t, db, sql)

	whole, err := ParseQwenWorkDB(db)
	if err != nil || len(whole) != 2 {
		t.Fatalf("whole parse = %d sessions err=%v, want 2 (ses_mid, ses_old)", len(whole), err)
	}

	ResetSQLiteDecodedRows()
	ss, err := ParseQwenWorkNewest(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 || ss[0].ID != "ses_mid" {
		t.Fatalf("newest = %+v, want the one session with prose (ses_mid): a newest chat with no words must not report the store empty (#4151)", ss)
	}
	if len(ss[0].Messages) != 1 || ss[0].Messages[0].Text != "Middle turn." {
		t.Fatalf("newest messages = %+v, want ses_mid held whole", ss[0].Messages)
	}
	// ses_top (1 join row) and ses_mid (1) stream through the narrowed read;
	// a whole-store read would decode all 8. The budget also has to leave the
	// side lookups room; it is the difference that the probe stopped reading.
	if n := SQLiteDecodedRows(); n > 4 {
		t.Fatalf("newest probe decoded %d rows, want O(one session), not the whole store's 8", n)
	}
}

// The same bound on agents.db: the newest conversation with prose answers the
// probe, not every row of a store that keeps growing.
func TestQwenWorkAgentsNewestProbeReadsOneChatNotTheStore(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(t.TempDir(), "agents.db")
	runSQLiteScript(t, db, agentsSchema+`
insert into chats values ('chat_old','Old chat','global',1798079000,1798079100,null,'C:/work/a',null);
insert into messages values ('mo1','msg-o1','chat_old','s1',1,'user','[{"type":"text","text":"Old words."}]','{}','',1798079010,1798079010);
insert into messages values ('mo2','msg-o2','chat_old','s1',2,'assistant','[{"type":"text","text":"Old answer."}]','{}','',1798079020,1798079020);
insert into messages values ('mo3','msg-o3','chat_old','s1',3,'user','[{"type":"text","text":"More old words."}]','{}','',1798079030,1798079030);
insert into chats values ('chat_mid','Middle chat','global',1798079200,1798079300,null,'C:/work/b',null);
insert into messages values ('mm1','msg-m1','chat_mid','s2',1,'user','[{"type":"text","text":"Middle words."}]','{}','',1798079210,1798079210);
insert into chats values ('chat_top','Top chat','global',1798079400,1798079500,null,'C:/work/c',null);
insert into messages values ('mt1','msg-t1','chat_top','s3',1,'user','[{"type":"tool-WebSearch","toolCallId":"w1","toolName":"WebSearch","state":"output-available"}]','{}','',1798079410,1798079410);
insert into chats values ('chat_del','Deleted newest','global',1798079600,1798079700,null,'C:/work/d',1798079700);
insert into messages values ('md1','msg-d1','chat_del','s4',1,'user','[{"type":"text","text":"Deleted words."}]','{}','',1798079610,1798079610);
`)
	whole, err := ParseQwenWorkAgentsDB(db)
	if err != nil || len(whole) != 2 {
		// chat_top carries only a tool part (no prose) and chat_del is
		// tombstoned, so the whole parse keeps chat_old and chat_mid.
		t.Fatalf("whole parse = %d sessions err=%v, want 2 (chat_old, chat_mid)", len(whole), err)
	}

	ResetSQLiteDecodedRows()
	ss, err := ParseQwenWorkAgentsNewest(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 || ss[0].ID != "chat_mid" {
		t.Fatalf("newest = %+v, want chat_mid: the newest live chat parses to nothing, and the newest overall is deleted — neither may report the store empty", ss)
	}
	if n := SQLiteDecodedRows(); n > 4 {
		t.Fatalf("newest probe decoded %d rows, want O(one chat), not the whole store's 6", n)
	}
}
