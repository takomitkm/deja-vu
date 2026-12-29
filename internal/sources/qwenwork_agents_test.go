package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// agentsSchema is the three-table shape Qwen Work 2.9.x writes to agents.db.
const agentsSchema = `create table chats(id text primary key, name text, project_id text, created_at integer, updated_at integer, archived_at integer, worktree_path text, deleted_at integer);
create table sub_chats(id text primary key, name text, chat_id text, session_id text, mode text, messages text, created_at integer, updated_at integer, model_level text, ext text);
create table messages(id text primary key, message_id text, chat_id text, sub_chat_id text, sequence integer, role text, parts text, metadata text, searchable_text text, created_at integer, updated_at integer);
`

func seedQwenWorkAgents(t *testing.T) string {
	t.Helper()
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(t.TempDir(), "agents.db")
	runSQLiteScript(t, db, agentsSchema)
	return db
}

func TestQwenWorkAgentsDBHappyPath(t *testing.T) {
	qwenWorkEnv(t)
	db := seedQwenWorkAgents(t)
	internalWorktree := filepath.ToSlash(filepath.Join(QwenWorkRoots()[0], "workspace", "abc", "task-workspaces", "ws1"))
	runSQLiteScript(t, db, `
insert into chats values ('chat-1','Synthetic quarterly report prep','global',1798079103,1798079300,null,'`+internalWorktree+`',null);
insert into sub_chats values ('sub-1','synthetic run','chat-1','runtime-uuid-1111','agent','[]',1798079103,1798079300,'','{}');
insert into messages values ('m1','msg-1','chat-1','sub-1',1,'user','[{"type":"text","text":"Draft the synthetic summary."},{"type":"text","text":"@[image:v1:abc123] "},{"type":"data-image","url":"data:image/png;base64,AAAA"}]','{}','',1798079105,1798079105);
insert into messages values ('m2','msg-2','chat-1','sub-1',2,'assistant','[{"type":"text","text":"Here is the synthetic summary."},{"type":"tool-bash","toolCallId":"t1","toolName":"bash","input":{"command":"ls"},"state":"output-available"},{"type":"tool-Thinking","toolCallId":"t2","input":{"text":"synthetic reasoning"}, "state":"output-available"},{"type":"artifact","title":"report"},{"type":"step-start"}]','{"modelId":"synthetic-model"}','',1798079110,1798079110);
insert into messages values ('m3','msg-3','chat-1','sub-1',3,'assistant','[{"type":"text","text":"Final answer."}]','{"modelId":"unknown"}','',1798079120,1798079120);
`)
	ss, err := ParseQwenWorkAgentsDB(db)
	if err != nil || len(ss) != 1 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	s := ss[0]
	if s.Harness != "qwenwork" || s.ID != "runtime-uuid-1111" || s.Path != db {
		t.Fatalf("session identity = %+v", s)
	}
	if s.Title != "Synthetic quarterly report prep" {
		t.Fatalf("title = %q", s.Title)
	}
	if s.Project != "-" || !s.ProjectFromDir {
		t.Fatalf("project=%q fromDir=%v, want - / true for the internal worktree", s.Project, s.ProjectFromDir)
	}
	if s.Started != time.Unix(1798079103, 0).UTC() || s.Updated != time.Unix(1798079300, 0).UTC() {
		t.Fatalf("times started=%v updated=%v", s.Started, s.Updated)
	}
	if s.Model == nil || s.Model.ID != "synthetic-model" {
		t.Fatalf("model = %+v", s.Model)
	}
	if len(s.Messages) != 3 {
		t.Fatalf("messages = %d: %+v", len(s.Messages), s.Messages)
	}
	if s.Messages[0].Role != "user" || s.Messages[0].Text != "Draft the synthetic summary." {
		t.Fatalf("user message = %+v", s.Messages[0])
	}
	if s.Messages[1].Role != "assistant" || s.Messages[1].Text != "Here is the synthetic summary." {
		t.Fatalf("assistant message = %+v", s.Messages[1])
	}
	if s.Messages[1].Time != time.Unix(1798079110, 0).UTC() {
		t.Fatalf("message time = %v", s.Messages[1].Time)
	}
	if s.ToolCalls["bash"] != 1 || len(s.ToolCalls) != 1 || s.ToolErrors != 0 {
		t.Fatalf("tool calls = %v errors=%d, want only bash x1", s.ToolCalls, s.ToolErrors)
	}
	for _, m := range s.Messages {
		if strings.Contains(m.Text, "synthetic reasoning") {
			t.Fatalf("tool-Thinking was indexed as text: %+v", m)
		}
	}
}

func TestQwenWorkAgentsDBThinkingNotAToolAndErrorsCounted(t *testing.T) {
	qwenWorkEnv(t)
	db := seedQwenWorkAgents(t)
	runSQLiteScript(t, db, `
insert into chats values ('chat-2','Synthetic tool run','global',1798079103,1798079200,null,'C:/work/demo-app',null);
insert into sub_chats values ('sub-2','synthetic run','chat-2','runtime-uuid-2222','agent','[]',1798079103,1798079200,'','{}');
insert into messages values ('m0','msg-0','chat-2','sub-2',1,'user','[{"type":"text","text":"Run the synthetic checks."}]','{}','',1798079104,1798079104);
insert into messages values ('m1','msg-1','chat-2','sub-2',2,'assistant','[{"type":"tool-Thinking","toolCallId":"t1","input":{"text":"think"}},{"type":"tool-Edit","toolCallId":"t2","toolName":"Edit","state":"output-error"},{"type":"tool-Edit","toolCallId":"t3","toolName":"Edit","state":"output-available"},{"type":"tool","toolCallId":"t4","state":"output-available"}]','{}','',1798079105,1798079105);
`)
	ss, err := ParseQwenWorkAgentsDB(db)
	if err != nil || len(ss) != 1 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	s := ss[0]
	if s.ToolCalls["Edit"] != 2 || s.ToolErrors != 1 {
		t.Fatalf("tool calls = %v errors=%d, want Edit x2 errors=1", s.ToolCalls, s.ToolErrors)
	}
	if _, ok := s.ToolCalls["Thinking"]; ok {
		t.Fatalf("tool-Thinking counted as tool: %v", s.ToolCalls)
	}
	if _, ok := s.ToolCalls[""]; ok || len(s.ToolCalls) != 1 {
		t.Fatalf("non-tool/empty tool parts counted: %v", s.ToolCalls)
	}
	if len(s.Messages) != 1 || s.Messages[0].Text != "Run the synthetic checks." {
		t.Fatalf("non-text parts indexed as messages: %+v", s.Messages)
	}
}

func TestQwenWorkAgentsDBSkipsDeletedArchivedAndEmptyChats(t *testing.T) {
	qwenWorkEnv(t)
	db := seedQwenWorkAgents(t)
	runSQLiteScript(t, db, `
insert into chats values ('chat-del','Deleted chat','global',1798079103,1798079200,null,'C:/work/del',1798079199);
insert into chats values ('chat-arc','Archived chat','global',1798079103,1798079200,1798079199,'C:/work/arc',null);
insert into chats values ('chat-zero','Empty chat','global',1798079103,1798079200,null,'C:/work/zero',null);
insert into chats values ('chat-ok','Kept chat','global',1798079103,1798079200,null,'C:/work/ok',null);
insert into messages values ('md1','msg-d1','chat-del','sub-x',1,'user','[{"type":"text","text":"deleted turn"}]','{}','',1798079105,1798079105);
insert into messages values ('ma1','msg-a1','chat-arc','sub-y',1,'user','[{"type":"text","text":"archived turn"}]','{}','',1798079105,1798079105);
insert into messages values ('mo1','msg-o1','chat-ok','sub-z',1,'user','[{"type":"text","text":"kept turn"}]','{}','',1798079105,1798079105);
`)
	ss, err := ParseQwenWorkAgentsDB(db)
	if err != nil || len(ss) != 1 {
		t.Fatalf("len=%d err=%v sessions=%+v", len(ss), err, ss)
	}
	if ss[0].ID != "chat-ok" || len(ss[0].Messages) != 1 || ss[0].Messages[0].Text != "kept turn" {
		t.Fatalf("session = %+v", ss[0])
	}
}

func TestQwenWorkAgentsDBDedupesRepeatedParts(t *testing.T) {
	qwenWorkEnv(t)
	db := seedQwenWorkAgents(t)
	runSQLiteScript(t, db, `
insert into chats values ('chat-3','Synthetic dedupe','global',1798079103,1798079200,null,'C:/work/dedupe',null);
insert into sub_chats values ('sub-3','synthetic run','chat-3','runtime-uuid-3333','agent','[]',1798079103,1798079200,'','{}');
insert into messages values ('m1','msg-1','chat-3','sub-3',1,'assistant','[{"type":"text","text":"same words"},{"type":"text","text":"same words"},{"type":"text","text":"continued"}]','{}','',1798079105,1798079105);
`)
	ss, err := ParseQwenWorkAgentsDB(db)
	if err != nil || len(ss) != 1 || len(ss[0].Messages) != 1 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	if got := ss[0].Messages[0].Text; got != "same words\ncontinued" {
		t.Fatalf("deduped text = %q", got)
	}
}

func TestQwenWorkAgentsDBSinceReturnsWholeSessions(t *testing.T) {
	qwenWorkEnv(t)
	db := seedQwenWorkAgents(t)
	runSQLiteScript(t, db, `
insert into chats values ('chat-old','Old chat','global',1798079000,1798079000,null,'C:/work/old',null);
insert into sub_chats values ('sub-old','run','chat-old','runtime-old','agent','[]',1798079000,1798079000,'','{}');
insert into messages values ('om1','msg-om1','chat-old','sub-old',1,'user','[{"type":"text","text":"old question"}]','{}','',1798079001,1798079001);
insert into messages values ('om2','msg-om2','chat-old','sub-old',2,'assistant','[{"type":"text","text":"old answer"}]','{}','',1798079002,1798079002);
insert into chats values ('chat-new','New chat','global',1798079100,1798079200,null,'C:/work/new',null);
insert into sub_chats values ('sub-new','run','chat-new','runtime-new','agent','[]',1798079100,1798079200,'','{}');
insert into messages values ('nm1','msg-nm1','chat-new','sub-new',1,'user','[{"type":"text","text":"new question"}]','{}','',1798079101,1798079101);
insert into messages values ('nm2','msg-nm2','chat-new','sub-new',2,'assistant','[{"type":"text","text":"new answer"}]','{}','',1798079102,1798079102);
`)
	ss, err := ParseQwenWorkAgentsDBSince(db, time.Unix(1798079200, 0))
	if err != nil || len(ss) != 1 {
		t.Fatalf("since len=%d err=%v", len(ss), err)
	}
	s := ss[0]
	if s.ID != "runtime-new" || len(s.Messages) != 2 {
		t.Fatalf("since session = %+v, want whole session with both turns", s)
	}
	// The watermark's own second goes back one whole second, so a turn written
	// in that second is still asked for.
	ss, err = ParseQwenWorkAgentsDBSince(db, time.Unix(1798079200, 0).Add(900*time.Millisecond))
	if err != nil || len(ss) != 1 || ss[0].ID != "runtime-new" {
		t.Fatalf("same-second since len=%d err=%v", len(ss), err)
	}
	ss, err = ParseQwenWorkAgentsDBSince(db, time.Unix(1798079205, 0))
	if err != nil || len(ss) != 0 {
		t.Fatalf("later since len=%d err=%v", len(ss), err)
	}
}

func TestQwenWorkAgentsDBIdentityAndAmbiguousSubChats(t *testing.T) {
	qwenWorkEnv(t)
	db := seedQwenWorkAgents(t)
	runSQLiteScript(t, db, `
insert into chats values ('chat-one','One subchat','global',1798079103,1798079200,null,'C:/work/one',null);
insert into sub_chats values ('sub-a','run','chat-one','runtime-one','agent','[]',1798079103,1798079200,'','{}');
insert into messages values ('one-m1','msg-one-1','chat-one','sub-a',1,'user','[{"type":"text","text":"one"}]','{}','',1798079105,1798079105);
insert into chats values ('chat-two','Two subchats','global',1798079103,1798079200,null,'C:/work/two',null);
insert into sub_chats values ('sub-b','run','chat-two','runtime-b','agent','[]',1798079103,1798079200,'','{}');
insert into sub_chats values ('sub-c','run','chat-two','runtime-c','agent','[]',1798079103,1798079200,'','{}');
insert into messages values ('two-m1','msg-two-1','chat-two','sub-b',1,'user','[{"type":"text","text":"two"}]','{}','',1798079105,1798079105);
insert into chats values ('chat-empty-sid','Empty session id','global',1798079103,1798079200,null,'C:/work/nosid',null);
insert into sub_chats values ('sub-d','run','chat-empty-sid','','agent','[]',1798079103,1798079200,'','{}');
insert into messages values ('sid-m1','msg-sid-1','chat-empty-sid','sub-d',1,'user','[{"type":"text","text":"no id"}]','{}','',1798079105,1798079105);
`)
	ss, err := ParseQwenWorkAgentsDB(db)
	if err != nil || len(ss) != 3 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	got := map[string]string{}
	for _, s := range ss {
		got[s.ID] = s.Project
	}
	for _, want := range []string{"runtime-one", "chat-two", "chat-empty-sid"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("missing session id %q in %v", want, got)
		}
	}
	if got["runtime-one"] != "work/one" {
		t.Fatalf("project for external worktree = %q, want work/one", got["runtime-one"])
	}
}

func TestQwenWorkAgentsDBTwinCollisionWithJSONL(t *testing.T) {
	home := qwenWorkEnv(t)
	db := seedQwenWorkAgents(t)
	runSQLiteScript(t, db, `
insert into chats values ('chat-twin','Twin chat','global',1798079103,1798079200,null,'C:/work/twin',null);
insert into sub_chats values ('sub-twin','run','chat-twin','runtime-twin','agent','[]',1798079103,1798079200,'','{}');
insert into messages values ('m1','msg-1','chat-twin','sub-twin',1,'user','[{"type":"text","text":"twin question"}]','{}','',1798079105,1798079105);
`)
	agentsHome := filepath.Join(home, "appdata")
	if err := os.MkdirAll(filepath.Join(agentsHome, "QwenWorkCN", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(db, filepath.Join(agentsHome, "QwenWorkCN", "data", "agents.db")); err != nil {
		t.Fatal(err)
	}
	// A gen1 JSONL twin under the projects root carries the same sessionId as
	// the agents.db sub_chats.session_id.
	jsonl := filepath.Join(home, ".qwenworkcn", "projects", "slug", "runtime-twin.jsonl")
	writeQwenWorkFile(t, jsonl, `{"type":"user","sessionId":"runtime-twin","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"twin question"},"message":{"role":"user","content":[]}}`+"\n")

	ss := LoadQwenWork()
	if len(ss) != 2 {
		t.Fatalf("LoadQwenWork = %d sessions, want the JSONL twin and the agents.db copy", len(ss))
	}
	if ss[0].ID != ss[1].ID || ss[0].ID != "runtime-twin" {
		t.Fatalf("twin ids = %q / %q, want both runtime-twin", ss[0].ID, ss[1].ID)
	}
	seen := map[string]bool{}
	for _, s := range ss {
		seen[s.Harness+":"+s.ID] = true
	}
	if len(seen) != 1 {
		t.Fatalf("distinct keys = %v, want one shared key", seen)
	}
}

func TestQwenWorkAgentsDBEnvOverrideAndMatcherExclusivity(t *testing.T) {
	home := qwenWorkEnv(t)
	if got := QwenWorkAppDataDirs(); len(got) != 2 || !strings.HasSuffix(got[0], filepath.Join("appdata", "QwenWorkCN", "data")) {
		t.Fatalf("QwenWorkAppDataDirs = %v", got)
	}
	agentsFile := filepath.Join(home, "appdata", "QwenWorkCN", "data", "agents.db")
	globalFile := filepath.Join(home, "appdata", "QwenWork", "data", "agents.db")
	writeQwenWorkFile(t, agentsFile, "sqlite")
	writeQwenWorkFile(t, globalFile, "sqlite")
	if dbs := QwenWorkAgentsDBs(); len(dbs) != 2 || dbs[0] != agentsFile || dbs[1] != globalFile {
		t.Fatalf("QwenWorkAgentsDBs = %v, want [%s %s]", dbs, agentsFile, globalFile)
	}
	if !QwenWorkAgentsMatch(agentsFile) || !QwenWorkAgentsMatch(globalFile) {
		t.Fatal("app-data agents.db not matched")
	}
	// Foreign locations and nested paths stay unclaimed: the matcher accepts
	// only agents.db directly under one of the two app-data dirs.
	for _, p := range []string{
		filepath.Join(home, "appdata", "Other", "data", "agents.db"),
		filepath.Join(home, "appdata", "QwenWorkCN", "data", "nested", "agents.db"),
		filepath.Join(home, ".qwenworkcn", "agents.db"),
		filepath.Join(t.TempDir(), "agents.db"),
		filepath.Join(home, ".qwenworkcn", ".harness", "flash-cli", "qwenwork", "qwenwork.db"),
	} {
		if QwenWorkAgentsMatch(p) {
			t.Fatalf("QwenWorkAgentsMatch(%q) = true, want false", p)
		}
	}
	// A zero-size agents.db is not listed (sqlite3 CLI creates a missing file
	// on open): the discovery skips it.
	if err := os.MkdirAll(filepath.Join(home, "appdata", "QwenWork", "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeQwenWorkFile(t, globalFile, "")
	if dbs := QwenWorkAgentsDBs(); len(dbs) != 1 || dbs[0] != agentsFile {
		t.Fatalf("QwenWorkAgentsDBs with an empty file = %v, want only the non-empty one", dbs)
	}
}

func TestQwenWorkAgentsDBMalformedInput(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(db, []byte("SQLite format 3\x00corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseQwenWorkAgentsDB(db); err == nil {
		t.Fatal("corrupt agents.db returned no error")
	}
	if ss, err := ParseQwenWorkAgentsDB(filepath.Join(t.TempDir(), "missing.db")); err != nil || len(ss) != 0 {
		t.Fatalf("missing db: ss=%v err=%v, want nil/nil", ss, err)
	}
}

func TestQwenWorkAgentsDBKindWiring(t *testing.T) {
	home := qwenWorkEnv(t)
	agentsFile := filepath.Join(home, "appdata", "QwenWorkCN", "data", "agents.db")
	writeQwenWorkFile(t, agentsFile, "sqlite")
	dbFile := filepath.Join(home, ".qwenworkcn", ".harness", "flash-cli", "qwenwork", "qwenwork.db")
	writeQwenWorkFile(t, dbFile, "sqlite")
	if k, ok := KindForPathKind(agentsFile); !ok || k.Name != "qwenwork-agents" || !k.IsDBBacked() {
		t.Fatalf("agents.db kind = %q ok=%v, want qwenwork-agents db-backed", k.Name, ok)
	}
	if k, ok := KindForPathKind(dbFile); !ok || k.Name != "qwenwork-db" || !k.IsDBBacked() {
		t.Fatalf("qwenwork.db kind = %q ok=%v, want qwenwork-db db-backed", k.Name, ok)
	}
}
