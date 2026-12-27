package index

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestQwenWorkIndexesJSONLAndDedupesCopies(t *testing.T) {
	tmp := hermeticDBEnv(t)
	root := filepath.Join(tmp, ".qwenworkcn")
	t.Setenv("DEJA_QWENWORK_ROOTS", root)

	dir := filepath.Join(tmp, "idx")
	internal := filepath.ToSlash(filepath.Join(root, "workspace", "abc"))
	line := `{"type":"workspace-directories","directories":["` + internal + `","C:/work/payments-api"]}` + "\n" +
		`{"type":"user","sessionId":"synthetic-shared","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Where is the retry budget set?"},"message":{"role":"user","content":[]}}` + "\n"
	for _, slug := range []string{"slug-a", "slug-b"} {
		p := filepath.Join(root, "projects", slug, "s.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	metas := sessionsOf(t, dir, "qwenwork")
	if len(metas) != 1 {
		t.Fatalf("qwenwork sessions = %d, want 1 after dedupe: %+v", len(metas), metas)
	}
	for _, m := range metas {
		if m.Project != "work/payments-api" {
			t.Fatalf("project = %q, want work/payments-api", m.Project)
		}
	}
}

func TestQwenWorkIndexesCanonicalSQLiteStore(t *testing.T) {
	tmp := hermeticDBEnv(t)
	if !sources.SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	root := filepath.Join(tmp, ".qwenworkcn")
	t.Setenv("DEJA_QWENWORK_ROOTS", root)
	db := filepath.Join(root, ".harness", "flash-cli", "qwenwork", "qwenwork.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "registry", "qwenwork", "qwenwork.sql"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	cmd.Stdin = strings.NewReader(string(schema))
	if out, seedErr := cmd.CombinedOutput(); seedErr != nil {
		t.Fatalf("build qwenwork store: %v: %s", seedErr, out)
	}
	dir := filepath.Join(tmp, "idx")
	if ensureErr := Ensure(dir, "", true, nil); ensureErr != nil {
		t.Fatal(ensureErr)
	}
	metas := sessionsOf(t, dir, "qwenwork")
	if len(metas) != 1 {
		t.Fatalf("qwenwork db sessions = %d, want 1: %+v", len(metas), metas)
	}
	for _, m := range metas {
		if m.ID != "ses_synthetic_1" || m.Project != "work/demo-app" {
			t.Fatalf("meta = %+v", m)
		}
	}
	s, ok, err := FindByIdentity(dir, "qwenwork", "ses_synthetic_1")
	if err != nil || !ok {
		t.Fatalf("FindByIdentity ok=%v err=%v", ok, err)
	}
	if len(s.Messages) < 2 || !strings.Contains(s.Messages[0].Text, "synthetic retry loop") {
		t.Fatalf("messages = %+v", s.Messages)
	}
}

func TestQwenWorkIndexDoesNotStealQwenCode(t *testing.T) {
	tmp := hermeticDBEnv(t)
	qwenRoot := filepath.Join(tmp, "qwen-code")
	t.Setenv("DEJA_QWEN_ROOT", qwenRoot)
	cnRoot := filepath.Join(tmp, ".qwenworkcn")
	t.Setenv("DEJA_QWENWORK_ROOTS", cnRoot)

	code := filepath.Join(qwenRoot, "projects", "-work-api", "chats", "registry-qwen.jsonl")
	if err := os.MkdirAll(filepath.Dir(code), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"type":"user","sessionId":"qwen-code-1","timestamp":"2026-12-20T09:00:00Z","message":{"role":"user","parts":[{"text":"Qwen Code turn."}]}}` + "\n"
	if err := os.WriteFile(code, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	qw := filepath.Join(cnRoot, "projects", "slug", "s.jsonl")
	if err := os.MkdirAll(filepath.Dir(qw), 0o755); err != nil {
		t.Fatal(err)
	}
	qwBody := `{"type":"user","sessionId":"qwenwork-1","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Qwen Work turn."},"message":{"role":"user","content":[]}}` + "\n"
	if err := os.WriteFile(qw, []byte(qwBody), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "idx")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if got := sessionsOf(t, dir, "qwen"); len(got) != 1 {
		t.Fatalf("qwen (Qwen Code) sessions = %d, want 1", len(got))
	}
	if got := sessionsOf(t, dir, "qwenwork"); len(got) != 1 {
		t.Fatalf("qwenwork sessions = %d, want 1", len(got))
	}
}

const qwenWorkAgentsTestSchema = `create table chats(id text primary key, name text, project_id text, created_at integer, updated_at integer, archived_at integer, worktree_path text, deleted_at integer);
create table sub_chats(id text primary key, name text, chat_id text, session_id text, mode text, messages text, created_at integer, updated_at integer, model_level text, ext text);
create table messages(id text primary key, message_id text, chat_id text, sub_chat_id text, sequence integer, role text, parts text, metadata text, searchable_text text, created_at integer, updated_at integer);
`

func seedQwenWorkAgentsIndex(t *testing.T, db, sql string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	body := qwenWorkAgentsTestSchema + sql
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	cmd.Stdin = strings.NewReader(body)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build agents.db: %v: %s", err, out)
	}
}

func TestQwenWorkIndexesAgentsDBStore(t *testing.T) {
	tmp := hermeticDBEnv(t)
	if !sources.SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	root := filepath.Join(tmp, ".qwenworkcn")
	t.Setenv("DEJA_QWENWORK_ROOTS", root)
	db := filepath.Join(sources.QwenWorkAppDataDirs()[0], "agents.db")
	internal := filepath.ToSlash(filepath.Join(root, "workspace", "abc"))
	seedQwenWorkAgentsIndex(t, db, `
insert into chats values ('chat-idx','Synthetic indexing check','global',1798079103,1798079300,null,'`+internal+`',null);
insert into sub_chats values ('sub-idx','run','chat-idx','runtime-index-1','agent','[]',1798079103,1798079300,'','{}');
insert into messages values ('mi1','msg-mi1','chat-idx','sub-idx',1,'user','[{"type":"text","text":"Why does the synthetic loop spin?"}]','{}','',1798079105,1798079105);
insert into messages values ('mi2','msg-mi2','chat-idx','sub-idx',2,'assistant','[{"type":"text","text":"Because the budget resets."},{"type":"tool-bash","toolCallId":"t1","toolName":"bash","state":"output-error"}]','{"modelId":"synthetic-model"}','',1798079110,1798079110);
`)
	dir := filepath.Join(tmp, "idx")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	metas := sessionsOf(t, dir, "qwenwork")
	if len(metas) != 1 {
		t.Fatalf("qwenwork agents sessions = %d, want 1: %+v", len(metas), metas)
	}
	m, ok := metas["qwenwork:runtime-index-1"]
	if !ok {
		t.Fatalf("no session under the sub-chat runtime id: %+v", metas)
	}
	if m.Project != "-" || m.Path != db || m.Title != "Synthetic indexing check" {
		t.Fatalf("meta = %+v", m)
	}
	s, ok, err := FindByIdentity(dir, "qwenwork", "runtime-index-1")
	if err != nil || !ok {
		t.Fatalf("FindByIdentity ok=%v err=%v", ok, err)
	}
	if len(s.Messages) < 2 || !strings.Contains(s.Messages[0].Text, "synthetic loop") {
		t.Fatalf("messages = %+v", s.Messages)
	}
	if s.ToolCalls["bash"] != 1 || s.ToolErrors != 1 || s.Model == nil || s.Model.ID != "synthetic-model" {
		t.Fatalf("derived = %+v model=%+v", s.ToolCalls, s.Model)
	}
}

func TestQwenWorkAgentsDBAndJSONLTwinMergeUnderAgentsDB(t *testing.T) {
	tmp := hermeticDBEnv(t)
	if !sources.SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	root := filepath.Join(tmp, ".qwenworkcn")
	t.Setenv("DEJA_QWENWORK_ROOTS", root)
	db := filepath.Join(sources.QwenWorkAppDataDirs()[0], "agents.db")
	seedQwenWorkAgentsIndex(t, db, `
insert into chats values ('chat-twin','Synthetic twin','global',1798079103,1798079300,null,'C:/work/twin',null);
insert into sub_chats values ('sub-twin','run','chat-twin','runtime-twin','agent','[]',1798079103,1798079300,'','{}');
insert into messages values ('mt1','msg-mt1','chat-twin','sub-twin',1,'user','[{"type":"text","text":"Where is the synthetic flag set?"}]','{}','',1798079105,1798079105);
insert into messages values ('mt2','msg-mt2','chat-twin','sub-twin',2,'assistant','[{"type":"text","text":"In the synthetic config file."}]','{}','',1798079110,1798079110);
`)
	jsonl := filepath.Join(root, "projects", "slug", "runtime-twin.jsonl")
	if err := os.MkdirAll(filepath.Dir(jsonl), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","sessionId":"runtime-twin","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Where is the synthetic flag set?"},"message":{"role":"user","content":[]}}` + "\n"
	if err := os.WriteFile(jsonl, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "idx")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	metas := sessionsOf(t, dir, "qwenwork")
	if len(metas) != 1 {
		t.Fatalf("qwenwork sessions = %d, want the twin merged into one: %+v", len(metas), metas)
	}
	m, ok := metas["qwenwork:runtime-twin"]
	if !ok {
		t.Fatalf("twin key missing: %+v", metas)
	}
	if m.Path != db {
		t.Fatalf("owner path = %q, want agents.db %q", m.Path, db)
	}
	if len(m.Copies) == 0 || m.Copies[0] != jsonl {
		t.Fatalf("twin copy not recorded: copies=%v jsonl=%s", m.Copies, jsonl)
	}
	s, ok, err := FindByIdentity(dir, "qwenwork", "runtime-twin")
	if err != nil || !ok {
		t.Fatalf("FindByIdentity ok=%v err=%v", ok, err)
	}
	sawAssistant := false
	for _, m := range s.Messages {
		if strings.Contains(m.Text, "synthetic config") {
			sawAssistant = true
		}
	}
	if len(s.Messages) < 2 || !sawAssistant {
		t.Fatalf("twin messages = %+v", s.Messages)
	}
}
