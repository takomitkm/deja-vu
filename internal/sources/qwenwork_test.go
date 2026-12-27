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
	internal := filepath.ToSlash(filepath.Join(QwenWorkRoots()[0], "workspace", "abc", "task-workspaces", "ws1"))
	body := strings.Join([]string{
		`{"type":"workspace-directories","directories":["` + internal + `","C:/work/payments-api"]}`,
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
	roots := QwenWorkRoots()
	cnInternal := filepath.ToSlash(filepath.Join(roots[0], "workspace", "abc", "task-workspaces", "ws1"))
	globalInternal := filepath.ToSlash(filepath.Join(roots[1], "workspace", "abc"))
	if got := qwenWorkProjectFromDirs([]string{cnInternal}); got != "" {
		t.Fatalf("internal-only dirs gave project %q, want empty", got)
	}
	if got := qwenWorkProjectFromDirs([]string{globalInternal, "D:/work/my-app"}); got != "work/my-app" {
		t.Fatalf("project = %q, want work/my-app", got)
	}
	slug := "C--Users-Dev--qwenworkcn-workspace-abc-task-workspaces-ws1"
	path := filepath.Join(t.TempDir(), "projects", slug, "s.jsonl")
	writeQwenWorkFile(t, path, `{"type":"user","timestamp":"2026-12-20T09:00:00Z","cwd":"`+cnInternal+`","humanInput":{"text":"Hello."},"message":{"role":"user","content":[]}}`+"\n")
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
	if s.ToolCalls["bash"] != 1 || len(s.ToolCalls) != 1 || s.ToolErrors != 0 {
		t.Fatalf("tool calls = %v errors=%d, want bash x1", s.ToolCalls, s.ToolErrors)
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

func TestQwenWorkDBSessionModelAndMessageFallback(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(t.TempDir(), "qwenwork.db")
	sql := `create table session(id text primary key, project_id text, directory text, title text, model text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, data text);
create table part(id text primary key, message_id text, session_id text, time_created integer, data text);
insert into session values ('ses_zai','global','C:/work/demo-app','Synthetic zai','{"id":"glm-5.3-flash","providerID":"zai"}',1798079103050,1798079113856);
insert into message values ('mz1','ses_zai',1798079103246,'{"role":"assistant","modelID":"other-model","time":{"created":1798079103246}}');
insert into part values ('pz1','mz1','ses_zai',1798079103250,'{"type":"text","text":"Session model wins."}');
insert into session values ('ses_fallback','global','C:/work/demo-app','Synthetic fallback','{}',1798079103050,1798079113856);
insert into message values ('mf1','ses_fallback',1798079103246,'{"role":"assistant","modelID":"fallback-model","time":{"created":1798079103246}}');
insert into part values ('pf1','mf1','ses_fallback',1798079103250,'{"type":"text","text":"Fallback model used."}');
`
	runSQLiteScript(t, db, sql)
	ss, err := ParseQwenWorkDB(db)
	if err != nil || len(ss) != 2 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	byID := map[string]model.Session{}
	for _, s := range ss {
		byID[s.ID] = s
	}
	zai := byID["ses_zai"]
	if zai.Model == nil || zai.Model.ID != "glm-5.3-flash" || zai.Model.Provider != "zai" {
		t.Fatalf("ses_zai model = %+v, want provider zai id glm-5.3-flash", zai.Model)
	}
	fallback := byID["ses_fallback"]
	if fallback.Model == nil || fallback.Model.ID != "fallback-model" {
		t.Fatalf("ses_fallback model = %+v, want message modelID fallback", fallback.Model)
	}
}

func TestQwenWorkDBToolPartsCountedNotProse(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(t.TempDir(), "qwenwork.db")
	sql := `create table session(id text primary key, project_id text, directory text, title text, model text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, data text);
create table part(id text primary key, message_id text, session_id text, time_created integer, data text);
insert into session values ('ses_tools','global','C:/work/demo-app','Synthetic tools','{}',1798079103050,1798079113856);
insert into message values ('mt1','ses_tools',1798079103246,'{"role":"assistant","time":{"created":1798079103246}}');
insert into part values ('pt0','mt1','ses_tools',1798079103250,'{"type":"text","text":"Tool summary body."}');
insert into part values ('pt1','mt1','ses_tools',1798079103251,'{"type":"tool","callID":"c1","tool":"bash","state":{"status":"completed","input":{"command":"secret-arg-token"},"output":"secret-output-token"}}');
insert into part values ('pt2','mt1','ses_tools',1798079103252,'{"type":"tool","callID":"c2","toolName":"Edit","state":{"status":"error","input":{"filePath":"/work/app/x.go"}}}');
insert into part values ('pt3','mt1','ses_tools',1798079103253,'{"type":"tool","callID":"c3","tool":"Write","state":"output-error"}');
insert into part values ('pt4','mt1','ses_tools',1798079103254,'{"type":"tool","callID":"c4","tool":"Thinking","state":{"status":"completed"}}');
insert into part values ('pt5','mt1','ses_tools',1798079103255,'{"type":"tool","callID":"c1","tool":"bash","state":{"status":"completed"}}');
`
	runSQLiteScript(t, db, sql)
	ss, err := ParseQwenWorkDB(db)
	if err != nil || len(ss) != 1 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	s := ss[0]
	if s.ToolCalls["bash"] != 1 || s.ToolCalls["Edit"] != 1 || s.ToolCalls["Write"] != 1 || len(s.ToolCalls) != 3 {
		t.Fatalf("tool calls = %v, want bash/Edit/Write once each", s.ToolCalls)
	}
	if s.ToolErrors != 2 {
		t.Fatalf("tool errors = %d, want 2 (error + output-error)", s.ToolErrors)
	}
	if _, ok := s.ToolCalls["Thinking"]; ok {
		t.Fatalf("Thinking counted as a tool: %v", s.ToolCalls)
	}
	if len(s.Messages) != 1 || s.Messages[0].Text != "Tool summary body." {
		t.Fatalf("tool arguments leaked into prose: %+v", s.Messages)
	}
	for _, m := range s.Messages {
		if strings.Contains(m.Text, "secret-arg-token") || strings.Contains(m.Text, "secret-output-token") {
			t.Fatalf("tool state indexed as prose: %q", m.Text)
		}
	}
}

func TestQwenWorkCompactionLegacyProjectsLookup(t *testing.T) {
	qwenWorkEnv(t)
	custom := t.TempDir()
	t.Setenv("DEJA_QWENWORK_ROOT", custom)
	legacy := filepath.Join(custom, "projects", "slug-a", "legacy-session-1.jsonl")
	writeQwenWorkFile(t, legacy, `{"type":"user","sessionId":"legacy-session-1","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Legacy turn."},"message":{"role":"user","content":[]}}`+"\n")
	plan := compactionPlanQwenWork("legacy-session-1", true)
	wantDir := filepath.Join(custom, "projects")
	foundSpec := false
	for _, sh := range plan.shallow {
		if sh.dir == wantDir && len(sh.rels) == 1 && sh.rels[0] == "legacy-session-1.jsonl" {
			foundSpec = true
		}
	}
	if !foundSpec {
		t.Fatalf("shallow plan = %+v, want bounded projects/<slug>/<id>.jsonl under %s", plan.shallow, wantDir)
	}
	cands := compactionCandidatesByID("qwenwork", "legacy-session-1")
	if len(cands) != 1 || cands[0].path != legacy {
		t.Fatalf("legacy candidates = %+v, want %s", cands, legacy)
	}
}

func TestQwenWorkCompactionDBProbe(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	root := QwenWorkRoots()[0]
	db := filepath.Join(root, ".harness", "flash-cli", "qwenwork", "qwenwork.db")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	runSQLiteScript(t, db, `create table session(id text primary key, project_id text, directory text, title text, model text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, data text);
create table part(id text primary key, message_id text, session_id text, time_created integer, data text);
insert into session values ('ses_present','global','C:/work/demo-app','Synthetic probe','{}',1798079103050,1798079113856);
insert into message values ('mp1','ses_present',1798079103246,'{"role":"user","time":{"created":1798079103246}}');
insert into part values ('pp1','mp1','ses_present',1798079103250,'{"type":"text","text":"Probe turn."}');
`)
	agents := filepath.Join(QwenWorkAppDataDirs()[0], "agents.db")
	if err := os.MkdirAll(filepath.Dir(agents), 0o755); err != nil {
		t.Fatal(err)
	}
	runSQLiteScript(t, agents, agentsSchema+`insert into chats values ('chat-present','Synthetic agents probe','global',1798079103,1798079200,null,'C:/work/demo-app',null);
insert into sub_chats values ('sub-present','run','chat-present','runtime-present','agent','[]',1798079103,1798079200,'','{}');
insert into messages values ('ma1','msg-ma1','chat-present','sub-present',1,'user','[{"type":"text","text":"Agents probe turn."}]','{}','',1798079105,1798079105);
`)
	if checked, found := compactionDBContainsID("qwenwork", db, "ses_present"); !checked || !found {
		t.Fatalf("qwenwork.db probe present: checked=%v found=%v", checked, found)
	}
	if checked, found := compactionDBContainsID("qwenwork", db, "ses_missing"); !checked || found {
		t.Fatalf("qwenwork.db probe missing: checked=%v found=%v", checked, found)
	}
	if checked, found := compactionDBContainsID("qwenwork", agents, "runtime-present"); !checked || !found {
		t.Fatalf("agents.db sub_chat probe: checked=%v found=%v", checked, found)
	}
	if checked, found := compactionDBContainsID("qwenwork", agents, "chat-present"); !checked || !found {
		t.Fatalf("agents.db chat probe: checked=%v found=%v", checked, found)
	}
	if checked, found := compactionDBContainsID("qwenwork", agents, "missing-id"); !checked || found {
		t.Fatalf("agents.db probe missing: checked=%v found=%v", checked, found)
	}
	if cands := compactionCandidatesByID("qwenwork", "ses_missing"); len(cands) != 0 {
		t.Fatalf("unknown id kept db candidates for a full parse: %+v", cands)
	}
	if cands := compactionCandidatesByID("qwenwork", "ses_present"); len(cands) != 1 || cands[0].path != db {
		t.Fatalf("ses_present candidates = %+v, want %s", cands, db)
	}
	if cands := compactionCandidatesByID("qwenwork", "runtime-present"); len(cands) != 1 || cands[0].path != agents {
		t.Fatalf("runtime-present candidates = %+v, want %s", cands, agents)
	}
	tr, err := ReadCompactionSession("qwenwork", "ses_present", "", "")
	if err != nil || tr.Path != db || len(tr.Session.Messages) == 0 {
		t.Fatalf("compaction read = %+v err=%v", tr, err)
	}
}

func TestQwenWorkInternalDirTracksConfiguredRoots(t *testing.T) {
	qwenWorkEnv(t)
	custom := t.TempDir()
	taskWs := filepath.Join(custom, "workspace", "abc", "task-workspaces", "ws1")
	siblingProject := filepath.Join(custom+"-other", "work", "app")
	t.Setenv("DEJA_QWENWORK_ROOTS", custom)
	if !qwenWorkInternalDir(custom) || !qwenWorkInternalDir(taskWs) {
		t.Fatal("custom DEJA_QWENWORK_ROOTS workspace not recognised as internal")
	}
	if qwenWorkInternalDir(custom+"-other") || qwenWorkInternalDir(siblingProject) {
		t.Fatal("sibling path sharing a root prefix misclassified as internal")
	}
	if got := qwenWorkProjectFromDirs([]string{filepath.ToSlash(taskWs), filepath.ToSlash(siblingProject)}); got != "work/app" {
		t.Fatalf("project = %q, want work/app from the external sibling dir", got)
	}
	path := filepath.Join(custom, "projects", "slug", "s.jsonl")
	writeQwenWorkFile(t, path, `{"type":"user","timestamp":"2026-12-20T09:00:00Z","cwd":"`+filepath.ToSlash(taskWs)+`","humanInput":{"text":"Hello."},"message":{"role":"user","content":[]}}`+"\n")
	ss, err := ParseQwenWorkFile(path)
	if err != nil || len(ss) != 1 || !ss[0].ProjectFromDir {
		t.Fatalf("custom-root workspace became a project: ss=%+v err=%v", ss, err)
	}
	t.Setenv("DEJA_QWENWORK_ROOTS", "")
	t.Setenv("DEJA_QWENWORK_ROOT", custom)
	if !qwenWorkInternalDir(taskWs) {
		t.Fatal("DEJA_QWENWORK_ROOT workspace not recognised as internal")
	}
	if !qwenWorkInternalDir(filepath.Join(Home(), ".qwenwork", "workspace", "abc")) {
		t.Fatal("default root workspace lost after adding DEJA_QWENWORK_ROOT")
	}
	// Transcripts copied from another machine keep the built-in layout in
	// their recorded paths; the component check marks those workspaces
	// internal even though these roots do not exist here, and matches a
	// directory name case-insensitively the way Windows paths are.
	if !qwenWorkInternalDir("/home/dev/.qwenworkcn/workspace/abc/task-workspaces/ws1") {
		t.Fatal("foreign-machine .qwenworkcn path not recognised as internal")
	}
	if !qwenWorkInternalDir("C:/Users/Dev/.QwenWorkCN/workspace/abc") {
		t.Fatal("foreign-machine path with different casing not recognised as internal")
	}
	if qwenWorkInternalDir("C:/Users/Dev/work/app") {
		t.Fatal("plain project path misclassified as internal")
	}
}

// TestQwenWorkDBSessionModelShapesAndToolStates pins the session.model
// shapes ParseQwenWorkDB promises beyond the one {id,providerID} case:
// a provider-only object supplies the provider that per-message modelID
// fallbacks carry (last non-empty message modelID wins, an empty one
// changes nothing), legacy plain-string and {modelID,provider} key shapes
// parse, and a session with no model anywhere stays nil. Tool parts
// without a callID must each count (no dedupe), and failure is decided
// by the state shape: bare "failed" and {"status":"failed"} are errors,
// null and a missing state are not.
func TestQwenWorkDBSessionModelShapesAndToolStates(t *testing.T) {
	qwenWorkEnv(t)
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not installed")
	}
	db := filepath.Join(t.TempDir(), "qwenwork.db")
	sql := `create table session(id text primary key, project_id text, directory text, title text, model text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, data text);
create table part(id text primary key, message_id text, session_id text, time_created integer, data text);
insert into session values ('ses_provider','global','C:/work/demo-app','Synthetic provider','{"providerID":"zai"}',1798079103050,1798079113856);
insert into message values ('mp1','ses_provider',1798079103246,'{"role":"assistant","modelID":"msg-a","time":{"created":1798079103246}}');
insert into part values ('pp1','mp1','ses_provider',1798079103250,'{"type":"text","text":"Provider-only session."}');
insert into message values ('mp2','ses_provider',1798079103346,'{"role":"assistant","modelID":"msg-b","time":{"created":1798079103346}}');
insert into part values ('pp2','mp2','ses_provider',1798079103350,'{"type":"text","text":"Later message wins."}');
insert into message values ('mp3','ses_provider',1798079103446,'{"role":"assistant","modelID":"","time":{"created":1798079103446}}');
insert into part values ('pp3','mp3','ses_provider',1798079103450,'{"type":"text","text":"Empty modelID changes nothing."}');
insert into session values ('ses_legacy','global','C:/work/demo-app','Synthetic legacy','"legacy-model"',1798079103050,1798079113856);
insert into message values ('ml1','ses_legacy',1798079103246,'{"role":"user","time":{"created":1798079103246}}');
insert into part values ('pl1','ml1','ses_legacy',1798079103250,'{"type":"text","text":"Legacy string model."}');
insert into session values ('ses_altkeys','global','C:/work/demo-app','Synthetic alt keys','{"modelID":"alt-shape","provider":"prov"}',1798079103050,1798079113856);
insert into message values ('ma1','ses_altkeys',1798079103246,'{"role":"user","time":{"created":1798079103246}}');
insert into part values ('pa1','ma1','ses_altkeys',1798079103250,'{"type":"text","text":"Alt-key model."}');
insert into session values ('ses_nomodel','global','C:/work/demo-app','Synthetic no model',null,1798079103050,1798079113856);
insert into message values ('mn1','ses_nomodel',1798079103246,'{"role":"user","time":{"created":1798079103246}}');
insert into part values ('pn1','mn1','ses_nomodel',1798079103250,'{"type":"text","text":"No model at all."}');
insert into session values ('ses_states','global','C:/work/demo-app','Synthetic states','{}',1798079103050,1798079113856);
insert into message values ('ms1','ses_states',1798079103246,'{"role":"assistant","time":{"created":1798079103246}}');
insert into part values ('ps0','ms1','ses_states',1798079103249,'{"type":"text","text":"Tool state shapes."}');
insert into part values ('ps1','ms1','ses_states',1798079103250,'{"type":"tool","tool":"bash","state":"failed"}');
insert into part values ('ps2','ms1','ses_states',1798079103251,'{"type":"tool","tool":"bash","state":{"status":"completed"}}');
insert into part values ('ps3','ms1','ses_states',1798079103252,'{"type":"tool","tool":"read","state":null}');
insert into part values ('ps4','ms1','ses_states',1798079103253,'{"type":"tool","tool":"read"}');
insert into part values ('ps5','ms1','ses_states',1798079103254,'{"type":"tool","tool":"grep","state":{"status":"failed"}}');
`
	runSQLiteScript(t, db, sql)
	ss, err := ParseQwenWorkDB(db)
	if err != nil || len(ss) != 5 {
		t.Fatalf("len=%d err=%v", len(ss), err)
	}
	byID := map[string]model.Session{}
	for _, s := range ss {
		byID[s.ID] = s
	}
	provider := byID["ses_provider"]
	if provider.Model == nil || provider.Model.Provider != "zai" || provider.Model.ID != "msg-b" {
		t.Fatalf("provider-only session model = %+v, want zai/msg-b from the last non-empty message modelID", provider.Model)
	}
	legacy := byID["ses_legacy"]
	if legacy.Model == nil || legacy.Model.ID != "legacy-model" || legacy.Model.Provider != "" {
		t.Fatalf("legacy plain-string model = %+v, want id legacy-model without a provider", legacy.Model)
	}
	alt := byID["ses_altkeys"]
	if alt.Model == nil || alt.Model.ID != "alt-shape" || alt.Model.Provider != "prov" {
		t.Fatalf("alt-keyed model object = %+v, want prov/alt-shape", alt.Model)
	}
	if m := byID["ses_nomodel"].Model; m != nil {
		t.Fatalf("session without any model = %+v, want nil", m)
	}
	states := byID["ses_states"]
	if states.ToolCalls["bash"] != 2 || states.ToolCalls["read"] != 2 || states.ToolCalls["grep"] != 1 || len(states.ToolCalls) != 3 {
		t.Fatalf("tool calls = %v, want bash x2 read x2 grep x1 (parts without callID must not dedupe)", states.ToolCalls)
	}
	if states.ToolErrors != 2 {
		t.Fatalf("tool errors = %d, want 2 (bare \"failed\" + {\"status\":\"failed\"}; null and missing state are not failures)", states.ToolErrors)
	}
}

// TestQwenWorkHeaderSeedsProjectAndCwdOnResumedRead asserts the absolute
// project a resumed read must keep from the lines before its offset —
// workspace-directories and the first external cwd — which the registry
// offset-equivalence check cannot see because it folds the same loss
// into both compared sides. The seed read is bounded (256 KiB) yet must
// still find a header at the top of a transcript longer than the cap.
func TestQwenWorkHeaderSeedsProjectAndCwdOnResumedRead(t *testing.T) {
	qwenWorkEnv(t)
	home := t.TempDir()
	internal := filepath.ToSlash(filepath.Join(QwenWorkRoots()[0], "workspace", "abc", "task-workspaces", "ws1"))

	wsd := `{"type":"workspace-directories","directories":["` + internal + `","C:/work/payments-api"]}` + "\n"
	firstUser := `{"type":"user","sessionId":"seed-1","timestamp":"2026-12-20T09:00:00Z","cwd":"` + internal + `","humanInput":{"text":"First turn."},"message":{"role":"user","content":[]}}` + "\n"
	turn := `{"type":"assistant","sessionId":"seed-1","timestamp":"2026-12-20T09:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"Second turn."}]}}` + "\n"

	// Case 1: only the workspace-directories line before the cut names the
	// project.
	wsdPath := filepath.Join(home, "seed-wsd.jsonl")
	writeQwenWorkFile(t, wsdPath, wsd+firstUser+turn)
	full, err := ParseQwenWorkFile(wsdPath)
	if err != nil || len(full) != 1 || full[0].Project != "work/payments-api" || full[0].ProjectFromDir {
		t.Fatalf("wsd full parse = %+v err=%v", full, err)
	}
	tail, err := ParseQwenWorkFileFromOffset(wsdPath, int64(len(wsd)+len(firstUser)))
	if err != nil || len(tail) != 1 || len(tail[0].Messages) != 1 || tail[0].Messages[0].Text != "Second turn." {
		t.Fatalf("wsd resumed parse = %+v err=%v", tail, err)
	}
	if tail[0].Project != "work/payments-api" || tail[0].ProjectFromDir {
		t.Fatalf("resumed read lost the header project: project=%q fromDir=%v", tail[0].Project, tail[0].ProjectFromDir)
	}

	// Case 2: no workspace-directories anywhere; only the first line records
	// an external cwd the resumed read must carry.
	cwdPath := filepath.Join(home, "seed-cwd.jsonl")
	cwdUser := `{"type":"user","sessionId":"seed-2","timestamp":"2026-12-20T09:00:00Z","cwd":"C:/work/app","humanInput":{"text":"First turn."},"message":{"role":"user","content":[]}}` + "\n"
	writeQwenWorkFile(t, cwdPath, cwdUser+strings.Replace(turn, "seed-1", "seed-2", 1))
	full, err = ParseQwenWorkFile(cwdPath)
	if err != nil || len(full) != 1 || full[0].Project != "work/app" || full[0].ProjectFromDir {
		t.Fatalf("cwd full parse = %+v err=%v", full, err)
	}
	tail, err = ParseQwenWorkFileFromOffset(cwdPath, int64(len(cwdUser)))
	if err != nil || len(tail) != 1 {
		t.Fatalf("cwd resumed parse = %+v err=%v", tail, err)
	}
	if tail[0].Project != "work/app" || tail[0].ProjectFromDir {
		t.Fatalf("resumed read lost the header cwd: project=%q fromDir=%v", tail[0].Project, tail[0].ProjectFromDir)
	}

	// Case 3: the cut sits past the 256 KiB seed window; a header at the top
	// of the file is still inside the bounded read.
	longPath := filepath.Join(home, "seed-long.jsonl")
	var b strings.Builder
	b.WriteString(wsd)
	b.WriteString(firstUser)
	padLine := `{"type":"user","sessionId":"seed-1","timestamp":"2026-12-20T09:00:02Z","cwd":"` + internal + `","humanInput":{"text":"padding"},"message":{"role":"user","content":[]}}` + "\n"
	for b.Len() < (256<<10)+4096 {
		b.WriteString(padLine)
	}
	seedLen := b.Len()
	b.WriteString(turn)
	writeQwenWorkFile(t, longPath, b.String())
	tail, err = ParseQwenWorkFileFromOffset(longPath, int64(seedLen))
	if err != nil || len(tail) != 1 {
		t.Fatalf("long resumed parse = %+v err=%v", tail, err)
	}
	if tail[0].Project != "work/payments-api" || tail[0].ProjectFromDir {
		t.Fatalf("resumed read past the header cap lost the header project: project=%q fromDir=%v", tail[0].Project, tail[0].ProjectFromDir)
	}
}
