package sources

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

func qwenWorkEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_QWENWORK_ROOTS", "")
	t.Setenv("DEJA_QWENWORK_ROOT", "")
	t.Setenv("DEJA_QWENWORK_APPDATA", filepath.Join(home, "appdata"))
	t.Setenv("DEJA_QWEN_ROOT", filepath.Join(home, "qwen-code"))
	return home
}

func writeQwenWorkFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestQwenWorkHumanInputAndWorkspaceDirectories(t *testing.T) {
	qwenWorkEnv(t)
	work := t.TempDir()
	slug := "C--Users-Dev--qwenworkcn-workspace-abc-task-workspaces-ws1"
	path := filepath.Join(work, ".qwenworkcn", "projects", slug, "session-1.jsonl")
	body := strings.Join([]string{
		`{"type":"workspace-directories","directories":["C:/Users/Dev/.qwenworkcn/workspace/abc/task-workspaces/ws1","C:/work/payments-api"]}`,
		`{"type":"user","sessionId":"synthetic-1","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Fix the synthetic retry loop."},"message":{"role":"user","content":[{"type":"text","text":"<system-reminder>Injected context</system-reminder>"},{"type":"text","text":"Fix the synthetic retry loop."}]}}`,
		`{"type":"assistant","sessionId":"synthetic-1","timestamp":"2026-12-20T09:00:01Z","message":{"role":"assistant","model":"synthetic-model","content":[{"type":"text","text":"<system-reminder>Model guidance</system-reminder>"},{"type":"text","text":"The budget resets on every attempt."}]}}`,
	}, "\n") + "\n"
	writeQwenWorkFile(t, path, body)

	ss, err := ParseQwenWorkFile(path)
	if err != nil || len(ss) != 1 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	s := ss[0]
	if s.Harness != "qwenwork" || s.ID != "synthetic-1" {
		t.Fatalf("harness=%q id=%q", s.Harness, s.ID)
	}
	if s.Project != "work/payments-api" || s.ProjectFromDir {
		t.Fatalf("project=%q fromDir=%v, want work/payments-api from workspace-directories", s.Project, s.ProjectFromDir)
	}
	if s.Model == nil || s.Model.ID != "synthetic-model" {
		t.Fatalf("model=%+v", s.Model)
	}
	if len(s.Messages) != 2 {
		t.Fatalf("messages=%d: %+v", len(s.Messages), s.Messages)
	}
	if s.Messages[0].Role != "user" || s.Messages[0].Text != "Fix the synthetic retry loop." {
		t.Fatalf("user message = %+v", s.Messages[0])
	}
	if s.Messages[1].Role != "assistant" || s.Messages[1].Text != "The budget resets on every attempt." {
		t.Fatalf("assistant message = %+v", s.Messages[1])
	}
	if s.Started.IsZero() || !s.Updated.After(s.Started) {
		t.Fatalf("times started=%v updated=%v", s.Started, s.Updated)
	}
}

func TestQwenWorkSystemReminderBlocksAreSkipped(t *testing.T) {
	qwenWorkEnv(t)
	path := filepath.Join(t.TempDir(), "chat.jsonl")
	body := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Human words."},"cwd":"C:/work/app","message":{"role":"user","content":[{"type":"text","text":"<system-reminder>secret harness context</system-reminder>"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-20T09:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"<system-reminder>do not index</system-reminder>"},{"type":"text","text":"Visible answer."}]}}`,
	}, "\n") + "\n"
	writeQwenWorkFile(t, path, body)
	ss, err := ParseQwenWorkFile(path)
	if err != nil || len(ss) != 1 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	for _, m := range ss[0].Messages {
		if strings.Contains(m.Text, "<system") {
			t.Fatalf("injected block was indexed: %+v", m)
		}
	}
	if len(ss[0].Messages) != 2 || ss[0].Messages[0].Text != "Human words." || ss[0].Messages[1].Text != "Visible answer." {
		t.Fatalf("messages=%+v", ss[0].Messages)
	}
}

func TestQwenWorkProjectNeverUsesSlugOrInternalWorkspace(t *testing.T) {
	qwenWorkEnv(t)
	if got := qwenWorkProjectFromDirs([]string{"C:/Users/Dev/.qwenworkcn/workspace/abc/task-workspaces/ws1"}); got != "" {
		t.Fatalf("internal-only dirs gave project %q, want empty", got)
	}
	if got := qwenWorkProjectFromDirs([]string{"C:/Users/Dev/.qwenwork/workspace/abc", "D:/work/my-app"}); got != "work/my-app" {
		t.Fatalf("project = %q, want work/my-app", got)
	}
	slug := "C--Users-Dev--qwenworkcn-workspace-abc-task-workspaces-ws1"
	path := filepath.Join(t.TempDir(), "projects", slug, "s.jsonl")
	writeQwenWorkFile(t, path, `{"type":"user","timestamp":"2026-12-20T09:00:00Z","cwd":"C:/Users/Dev/.qwenworkcn/workspace/abc/task-workspaces/ws1","humanInput":{"text":"Hello."},"message":{"role":"user","content":[]}}`+"\n")
	ss, err := ParseQwenWorkFile(path)
	if err != nil || len(ss) != 1 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	if !ss[0].ProjectFromDir {
		t.Fatalf("slug-only transcript claimed project %q without an observed directory", ss[0].Project)
	}
}

func TestQwenWorkToolUseAndToolResultBecomeWorkRecords(t *testing.T) {
	qwenWorkEnv(t)
	path := filepath.Join(t.TempDir(), "tools.jsonl")
	body := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-20T09:00:00Z","cwd":"C:/work/app","humanInput":{"text":"Run the checks."},"message":{"role":"user","content":[]}}`,
		`{"type":"assistant","timestamp":"2026-12-20T09:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"tc1","name":"Bash","input":{"command":"go test ./..."}},{"type":"tool_use","id":"te1","name":"Edit","input":{"file_path":"/work/app/parser.go","old_string":"a","new_string":"b"}}]}}`,
		`{"type":"user","timestamp":"2026-12-20T09:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tc1","content":"ok\tsynthetic/package"}]}}`,
	}, "\n") + "\n"
	writeQwenWorkFile(t, path, body)
	ss, err := ParseQwenWorkFile(path)
	if err != nil || len(ss) != 1 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	s := ss[0]
	var sawCommand, sawEdit bool
	for _, m := range s.Messages {
		switch m.Role {
		case RoleCommand:
			sawCommand = strings.Contains(m.Text, "$ go test ./...")
		case RoleEdit:
			sawEdit = strings.Contains(m.Text, "parser.go")
		}
	}
	if !sawCommand || !sawEdit {
		t.Fatalf("missing work records: command=%v edit=%v in %+v", sawCommand, sawEdit, s.Messages)
	}
}

func TestQwenWorkMalformedAndMissingFieldsAreSkipped(t *testing.T) {
	qwenWorkEnv(t)
	path := filepath.Join(t.TempDir(), "broken.jsonl")
	body := strings.Join([]string{
		`{not json`,
		`{}`,
		`{"type":"runtime-config","model":"x"}`,
		`{"type":"workspace-directories","directories":null}`,
		`{"type":"user","timestamp":"bad-date","message":null}`,
		`{"type":"user","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Still readable."},"message":{"role":"user","content":[{"type":"text","text":123}]}}`,
	}, "\n") + "\n"
	writeQwenWorkFile(t, path, body)
	ss, err := ParseQwenWorkFile(path)
	if err != nil || len(ss) != 1 || len(ss[0].Messages) != 1 || ss[0].Messages[0].Text != "Still readable." {
		t.Fatalf("ss=%+v err=%v", ss, err)
	}
}

func TestQwenWorkOffsetParsingAndResumes(t *testing.T) {
	qwenWorkEnv(t)
	path := filepath.Join(t.TempDir(), "offset.jsonl")
	first := `{"type":"user","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"First turn."},"message":{"role":"user","content":[]}}` + "\n"
	second := `{"type":"assistant","timestamp":"2026-12-20T09:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"Second turn."}]}}` + "\n"
	writeQwenWorkFile(t, path, first+second)
	ss, err := ParseQwenWorkFileFromOffset(path, int64(len(first)))
	if err != nil || len(ss) != 1 || len(ss[0].Messages) != 1 || ss[0].Messages[0].Text != "Second turn." {
		t.Fatalf("offset parse ss=%+v err=%v", ss, err)
	}
	if !qwenWorkResumes(path, 0) {
		t.Fatal("offset 0 must resume")
	}
}

func TestQwenWorkDiscoveryMatchAndRoots(t *testing.T) {
	home := qwenWorkEnv(t)
	cn := filepath.Join(home, ".qwenworkcn")
	global := filepath.Join(home, ".qwenwork")
	code := filepath.Join(home, "qwen-code")
	cnFile := filepath.Join(cn, "projects", "slug", "a.jsonl")
	globalFile := filepath.Join(global, "projects", "slug", "b.jsonl")
	codeFile := filepath.Join(code, "projects", "p", "chats", "c.jsonl")
	dbFile := filepath.Join(cn, ".harness", "flash-cli", "qwenwork", "qwenwork.db")
	agentsFile := filepath.Join(QwenWorkAppDataDirs()[0], "agents.db")
	for _, p := range []string{cnFile, globalFile, codeFile, dbFile} {
		writeQwenWorkFile(t, p, "")
	}
	writeQwenWorkFile(t, agentsFile, "sqlite")
	files := QwenWorkSessionFiles()
	if len(files) != 2 {
		t.Fatalf("session files = %v, want the two qwenwork roots only", files)
	}
	if !QwenWorkUnderRoot(cnFile) || !QwenWorkUnderRoot(globalFile) || QwenWorkUnderRoot(codeFile) {
		t.Fatalf("UnderRoot misclassified: cn=%v global=%v code=%v",
			QwenWorkUnderRoot(cnFile), QwenWorkUnderRoot(globalFile), QwenWorkUnderRoot(codeFile))
	}
	if !QwenWorkDBMatch(dbFile) || QwenWorkDBMatch(codeFile) || QwenWorkDBMatch(agentsFile) {
		t.Fatal("DBMatch misclassified")
	}
	if !QwenWorkAgentsMatch(agentsFile) || QwenWorkAgentsMatch(dbFile) || QwenWorkAgentsMatch(codeFile) {
		t.Fatal("AgentsMatch misclassified")
	}
	if !QwenWorkAgentsMatch(agentsFile) || len(QwenWorkAgentsDBs()) != 1 || QwenWorkAgentsDBs()[0] != agentsFile {
		t.Fatalf("QwenWorkAgentsDBs = %v, want [%s]", QwenWorkAgentsDBs(), agentsFile)
	}
	found := false
	for _, h := range Registry() {
		if h.Name != "qwenwork" {
			continue
		}
		found = true
		for _, k := range h.Kinds {
			if k.Match(cnFile) || k.Match(dbFile) || k.Match(agentsFile) {
				continue
			}
			t.Fatalf("kind %q failed to match qwenwork store", k.Name)
		}
	}
	if !found {
		t.Fatal("qwenwork missing from registry")
	}
	// Qwen Code's kind must still claim its own file and nothing of Qwen Work's.
	qwenKind := FileKind{
		Name:  "qwen",
		Match: func(p string) bool { return ingestio.UnderRoot(p, filepath.Join(QwenRoot(), "projects"), ".jsonl") },
	}
	if !qwenKind.Match(codeFile) || qwenKind.Match(cnFile) || qwenKind.Match(globalFile) {
		t.Fatal("qwen code root matcher overlaps qwenwork or missed its own file")
	}
}

func TestQwenWorkDuplicateCopiesDedupeInIndex(t *testing.T) {
	home := qwenWorkEnv(t)
	cn := filepath.Join(home, ".qwenworkcn", "projects")
	// The same sessionId appears under two slugs, as Qwen Work does with
	// -sessions-<hash>-mnt copies.
	line := `{"type":"user","sessionId":"synthetic-shared","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Shared turn."},"message":{"role":"user","content":[]}}` + "\n"
	writeQwenWorkFile(t, filepath.Join(cn, "slug-a", "one.jsonl"), line)
	writeQwenWorkFile(t, filepath.Join(cn, "slug-b", "two.jsonl"), line)
	ss := LoadQwenWork()
	if len(ss) != 2 {
		t.Fatalf("loader returned %d sessions (two files, same sessionId), want 1 after dedupe", len(ss))
	}
	// Load returns one session per file; the index dedupes by session ID, so
	// assert the two parses agree on ID and that map dedupe collapses them.
	if ss[0].ID != ss[1].ID || ss[0].Harness != "qwenwork" {
		t.Fatalf("copies disagree: %+v / %+v", ss[0], ss[1])
	}
	byID := map[string]model.Session{}
	for _, s := range ss {
		byID[s.Harness+":"+s.ID] = s
	}
	if len(byID) != 1 {
		t.Fatalf("dedupe produced %d sessions", len(byID))
	}
}

func TestQwenWorkDBParsesCanonicalStore(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(QwenWorkRoots()[0], ".harness", "flash-cli", "qwenwork", "qwenwork.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	sql := `create table session(id text primary key, project_id text, directory text, title text, model text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, data text);
create table part(id text primary key, message_id text, session_id text, time_created integer, data text);
insert into session values ('ses_s1','global','C:/work/demo-app','New session - 2026-12-24T00:00:00.000Z','{"id":"synthetic-model"}',1798079103050,1798079113856);
insert into message values ('msg_1','ses_s1',1798079103145,'{"role":"user","time":{"created":1798079103145}}');
insert into part values ('p1','msg_1','ses_s1',1798079103152,'{"type":"text","text":"Why does the synthetic loop spin?"}');
insert into part values ('p2','msg_1','ses_s1',1798079103153,'{"type":"reasoning","text":"ignored reasoning"}');
insert into message values ('msg_2','ses_s1',1798079103246,'{"role":"assistant","modelID":"synthetic-model","time":{"created":1798079103246}}');
insert into part values ('p3','msg_2','ses_s1',1798079105654,'{"type":"step-start"}');
insert into part values ('p4','msg_2','ses_s1',1798079105655,'{"type":"text","text":"Because the budget resets."}');
insert into part values ('p5','msg_2','ses_s1',1798079105656,'{"type":"tool","callID":"c1","tool":"bash","state":{"status":"completed"}}');
insert into session values ('ses_empty','global','C:/work/empty','New session - 2026-12-24T00:00:00.000Z','{}',1798079103050,1798079103050);
`
	runSQLiteScript(t, db, sql)
	ss, err := ParseQwenWorkDB(db)
	if err != nil || len(ss) != 1 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	s := ss[0]
	if s.Harness != "qwenwork" || s.ID != "ses_s1" || s.Project != "work/demo-app" || s.Title != "" {
		t.Fatalf("session = %+v", s)
	}
	if s.Started != time.UnixMilli(1798079103050).UTC() || s.Updated != time.UnixMilli(1798079113856).UTC() {
		t.Fatalf("times = %v / %v", s.Started, s.Updated)
	}
	if s.Model == nil || s.Model.ID != "synthetic-model" {
		t.Fatalf("model=%+v", s.Model)
	}
	if len(s.Messages) != 2 || s.Messages[0].Role != "user" ||
		s.Messages[0].Text != "Why does the synthetic loop spin?" ||
		s.Messages[1].Role != "assistant" || s.Messages[1].Text != "Because the budget resets." {
		t.Fatalf("messages=%+v", s.Messages)
	}
	newest, err := ParseQwenWorkNewest(db)
	if err != nil || len(newest) != 1 || newest[0].ID != "ses_s1" {
		t.Fatalf("newest=%+v err=%v", newest, err)
	}
	// Registry kinds must claim the canonical store and parse it too.
	k, ok := KindForPathKind(db)
	if !ok || k.Name != "qwenwork-db" {
		t.Fatalf("db kind = %q ok=%v, want qwenwork-db", k.Name, ok)
	}
	parsed, err := k.Parse(db, 0)
	if err != nil || len(parsed) != 1 || parsed[0].ID != "ses_s1" {
		t.Fatalf("registry db parse = %+v err=%v", parsed, err)
	}
	if got := qwenWorkDBTitle("New session - 2026-12-24T00:00:00.000Z"); got != "" {
		t.Fatalf("placeholder title not ignored: %q", got)
	}
	if got := qwenWorkDBTitle("Synthetic conversation"); got != "Synthetic conversation" {
		t.Fatalf("real title changed: %q", got)
	}
}

func runSQLiteScript(t *testing.T, db, sql string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	cmd.Stdin = strings.NewReader(sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seed sqlite fixture: %v: %s", err, out)
	}
}

func TestQwenWorkDBMalformedInput(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(db, []byte("SQLite format 3\x00corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseQwenWorkDB(db); err == nil {
		t.Fatal("corrupt database returned no error")
	}
}

func TestQwenWorkIdentifyDBsAndEnvOverride(t *testing.T) {
	home := qwenWorkEnv(t)
	db := filepath.Join(home, ".qwenworkcn", "v2", "1", "identities", "identity-a", "qwapp", "qwenwork.db")
	writeQwenWorkFile(t, db, "")
	dbs := QwenWorkDBs()
	if len(dbs) != 1 || dbs[0] != db {
		t.Fatalf("QwenWorkDBs = %v, want [%s]", dbs, db)
	}
	alt := t.TempDir()
	t.Setenv("DEJA_QWENWORK_ROOTS", alt)
	roots := QwenWorkRoots()
	if len(roots) != 1 || roots[0] != alt {
		t.Fatalf("roots after override = %v", roots)
	}
}

func TestQwenWorkDBNullAndBadJSONRows(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(t.TempDir(), "qwenwork.db")
	sql := `create table session(id text primary key, project_id text, directory text, title text, model text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, data text);
create table part(id text primary key, message_id text, session_id text, time_created integer, data text);
insert into session values ('ses_x','global',null,null,null,0,0);
insert into message values ('m1','ses_x',0,'{}');
insert into part values ('p1','m1','ses_x',0,'{}');
insert into message values ('m2','ses_x',0,'{not json');
insert into part values ('p2','m2','ses_x',0,'{"type":"text","text":"orphan"}');
insert into message values ('m3','ses_x',0,'{"role":"system"}');
insert into part values ('p3','m3','ses_x',0,'{"type":"text","text":"system text"}');
insert into message values ('m4','ses_x',0,'{"role":"user"}');
insert into part values ('p4','m4','ses_x',0,'{"type":"text","text":"  "}');
insert into message values ('m5','ses_x',0,'{"role":"user"}');
insert into part values ('p5','m5','ses_x',0,'{"type":"text","text":"Kept text"}');
`
	runSQLiteScript(t, db, sql)
	ss, err := ParseQwenWorkDB(db)
	if err != nil || len(ss) != 1 || len(ss[0].Messages) != 1 || ss[0].Messages[0].Text != "Kept text" {
		t.Fatalf("ss=%+v err=%v", ss, err)
	}
	// Placeholder timestamps must not fabricate a clock.
	if !ss[0].Started.IsZero() || !ss[0].Updated.IsZero() {
		t.Fatalf("started=%v updated=%v, want zero", ss[0].Started, ss[0].Updated)
	}
}

func TestQwenWorkCompactionPlanIsBounded(t *testing.T) {
	qwenWorkEnv(t)
	plan := compactionPlanQwenWork("ses_synthetic", true)
	if len(plan.shallow) == 0 {
		t.Fatal("no bounded shallow candidates")
	}
	if got := compactionPlanQwenWork("../unsafe", false); len(got.direct)+len(got.shallow) != 0 {
		t.Fatalf("unsafe id produced candidates: %+v", got)
	}
}
