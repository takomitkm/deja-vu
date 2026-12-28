package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// joyclawEnv pins every root JoyClaw's parser and the OpenClaw exclusivity
// check read, so a test never sees the machine's real JoyClaw state.
func joyclawEnv(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(tmp, "appdata"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("DEJA_JOYCLAW_ROOT", "")
	t.Setenv("DEJA_OPENCLAW_ROOT", "")
	t.Setenv("OPENCLAW_STATE_DIR", "")
	return tmp
}

func joyclawWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func joyclawSessionPath(root, agent, id string) string {
	return filepath.Join(root, agent, "sessions", id+".jsonl")
}

// joyclawEnvAppData is the Electron userData directory JoyClaw resolves to
// under the pinned joyclawEnv: %APPDATA%\JoyClaw on Windows,
// ~/Library/Application Support/JoyClaw on macOS and ~/.config/JoyClaw
// elsewhere.
func joyclawEnvAppData(tmp string) string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(tmp, "appdata", "JoyClaw")
	case "darwin":
		return filepath.Join(tmp, "home", "Library", "Application Support", "JoyClaw")
	default:
		return filepath.Join(tmp, "home", ".config", "JoyClaw")
	}
}

func TestJoyClawDefaultRootsAndPathExclusivity(t *testing.T) {
	tmp := joyclawEnv(t)
	wantState := filepath.Join(joyclawEnvAppData(tmp), "state")
	if got := JoyClawStateDir(); got != wantState {
		t.Errorf("JoyClawStateDir = %q, want %q", got, wantState)
	}
	wantRoot := filepath.Join(wantState, "agents")
	if got := JoyClawRoot(); got != wantRoot {
		t.Errorf("JoyClawRoot = %q, want %q", got, wantRoot)
	}

	oc := findKind(t, allHarnesses(), "openclaw")
	jc := findKind(t, allHarnesses(), "joyclaw")
	jcp := joyclawSessionPath(wantRoot, "main", "synthetic-001")
	if !JoyClawUnderRoot(jcp) || !jc.Match(jcp) {
		t.Fatalf("JoyClawUnderRoot/Match(%q) = false, want true", jcp)
	}
	if oc.Match(jcp) {
		t.Errorf("openclaw kind claimed JoyClaw's transcript %q", jcp)
	}
	// JoyClaw points OPENCLAW_STATE_DIR at its own state directory, so the
	// same path falls inside OpenClaw's root too. The exclusivity guard is
	// what keeps it joyclaw's: without it OpenClaw claims the transcript.
	t.Setenv("OPENCLAW_STATE_DIR", wantState)
	if oc.Match(jcp) {
		t.Errorf("openclaw claimed a JoyClaw transcript even with OPENCLAW_STATE_DIR=%q", wantState)
	}
	if !jc.Match(jcp) {
		t.Errorf("joyclaw kind rejected its transcript under OPENCLAW_STATE_DIR=%q", wantState)
	}
	if !underJoyClawState(filepath.Join(wantState, "tasks", "runs.sqlite")) {
		t.Error("underJoyClawState rejected a file inside JoyClaw's state dir")
	}
	if underJoyClawState(filepath.Join(wantState+"-alt", "agents", "main", "sessions", "s.jsonl")) {
		t.Error("underJoyClawState accepted a sibling-prefix path")
	}

	// The same pi-v3 bytes under an OpenClaw root belong to OpenClaw.
	ocRoot := filepath.Join(tmp, "openclaw-root")
	t.Setenv("DEJA_OPENCLAW_ROOT", ocRoot)
	ocp := joyclawSessionPath(ocRoot, "main", "synthetic-001")
	if !oc.Match(ocp) {
		t.Errorf("openclaw kind rejected its own transcript %q", ocp)
	}
	if jc.Match(ocp) {
		t.Errorf("joyclaw kind claimed OpenClaw's transcript %q", ocp)
	}

	// DEJA_JOYCLAW_ROOT moves both discovery and Match together.
	moved := filepath.Join(tmp, "moved-joyclaw")
	t.Setenv("DEJA_JOYCLAW_ROOT", moved)
	mp := joyclawSessionPath(moved, "daily-office", "synthetic-002")
	if !JoyClawUnderRoot(mp) || !jc.Match(mp) {
		t.Errorf("moved JoyClaw root rejected %q", mp)
	}
	if oc.Match(filepath.Join(wantRoot, "main", "sessions", "old.jsonl")) {
		t.Error("openclaw claimed a JoyClaw transcript even after the override")
	}
	if underJoyClawState("") {
		t.Error("underJoyClawState accepted an empty path")
	}
}

// JoyClaw points OPENCLAW_STATE_DIR at its own state directory, so OpenClaw's
// root, sidecar scan and per-agent store scan walk JoyClaw's tree as well. A
// JoyClaw sessions.json (or models.json, or any agent SQLite under that state)
// is JoyClaw's: OpenClaw's sidecar list, agent-DB list and openclaw-db kind all
// decline it, while an OpenClaw store outside JoyClaw's state keeps its own.
func TestOpenClawDeclinesJoyClawStateSidecarsAndStores(t *testing.T) {
	tmp := joyclawEnv(t)
	wantState := filepath.Join(joyclawEnvAppData(tmp), "state")
	t.Setenv("OPENCLAW_STATE_DIR", wantState)
	root := filepath.Join(wantState, "agents")
	sidecar := filepath.Join(root, "main", "sessions", "sessions.json")
	transcript := joyclawSessionPath(root, "main", "synthetic-sidecar")
	models := filepath.Join(root, "main", "agent", "models.json")
	db := filepath.Join(root, "main", "agent", "openclaw-agent.sqlite")
	for _, p := range []string{sidecar, transcript, models, db} {
		joyclawWrite(t, p, "{}")
	}

	if got := OpenClawSidecarFiles(); len(got) != 0 {
		t.Errorf("OpenClawSidecarFiles claimed JoyClaw files: %v", got)
	}
	if got := OpenClawAgentDBs(); len(got) != 0 {
		t.Errorf("OpenClawAgentDBs claimed a JoyClaw store: %v", got)
	}
	if ocdb := findKind(t, allHarnesses(), "openclaw-db"); ocdb.Match(db) {
		t.Errorf("openclaw-db kind matched JoyClaw's path %q", db)
	}
	if got := KindForPath(db); got != "" {
		t.Errorf("KindForPath(%q) = %q, want no kind", db, got)
	}
	if got := JoyClawSidecarFiles(); !slices.Equal(got, []string{sidecar}) {
		t.Errorf("JoyClawSidecarFiles = %v, want [%s]", got, sidecar)
	}

	// A real OpenClaw store outside JoyClaw's state keeps its sidecars and
	// per-agent SQLite store.
	ocState := filepath.Join(tmp, "openclaw-state")
	ocRoot := filepath.Join(ocState, "agents")
	t.Setenv("OPENCLAW_STATE_DIR", ocState)
	ocSidecar := filepath.Join(ocRoot, "main", "sessions", "sessions.json")
	ocDB := filepath.Join(ocRoot, "main", "agent", "openclaw-agent.sqlite")
	for _, p := range []string{ocSidecar, ocDB} {
		joyclawWrite(t, p, "{}")
	}
	if got := OpenClawSidecarFiles(); !slices.Equal(got, []string{ocSidecar}) {
		t.Errorf("OpenClawSidecarFiles = %v, want [%s]", got, ocSidecar)
	}
	if got := OpenClawAgentDBs(); !slices.Equal(got, []string{ocDB}) {
		t.Errorf("OpenClawAgentDBs = %v, want [%s]", got, ocDB)
	}
}

// On Windows one directory has many spellings: %APPDATA% is what the
// environment wrote, a hook or config can hand the state path over in another
// case or with forward slashes, and the filesystem treats them as one. The
// guard folds case (EqualFold) there; on POSIX /JoyClaw and /joyclaw are two
// different directories and stay distinct.
func TestJoyClawUnderStateCanonicalAndWindowsCase(t *testing.T) {
	const winState = `C:\Users\Synthetic\AppData\Roaming\JoyClaw\state`
	cases := []struct {
		name  string
		goos  string
		state string
		p     string
		want  bool
	}{
		{"windows inside same case", "windows", winState, winState + `\tasks\runs.sqlite`, true},
		{"windows inside case-folded", "windows", winState, `c:\users\synthetic\appdata\roaming\joyclaw\STATE\agents\main\sessions\s.jsonl`, true},
		{"windows inside forward slashes", "windows", winState, `C:/Users/Synthetic/AppData/Roaming/JoyClaw/state/agents/main/sessions/s.jsonl`, true},
		{"windows sibling prefix", "windows", winState, `C:\Users\Synthetic\AppData\Roaming\JoyClaw\state-alt\agents\main\sessions\s.jsonl`, false},
		{"windows state itself", "windows", winState, winState, false},
		{"posix inside", "linux", "/home/synth/.config/JoyClaw/state", "/home/synth/.config/JoyClaw/state/agents/main/sessions/s.jsonl", true},
		{"posix case differs", "linux", "/home/synth/.config/JoyClaw/state", "/home/synth/.config/joyclaw/state/agents/main/sessions/s.jsonl", false},
		{"posix sibling prefix", "linux", "/home/synth/.config/JoyClaw/state", "/home/synth/.config/JoyClaw/state-alt/x", false},
		{"empty path", "windows", winState, "", false},
		{"empty state", "windows", "", winState + `\x`, false},
	}
	for _, tc := range cases {
		if got := underJoyClawStateFor(tc.goos, tc.state, tc.p); got != tc.want {
			t.Errorf("%s: underJoyClawStateFor(%q, %q, %q) = %v, want %v", tc.name, tc.goos, tc.state, tc.p, got, tc.want)
		}
	}
	if runtime.GOOS != "windows" {
		tmp := joyclawEnv(t)
		appData := joyclawEnvAppData(tmp)
		state := filepath.Join(appData, "state")
		if !underJoyClawState(filepath.Join(state, "agents", "main", "sessions", "s.jsonl")) {
			t.Error("underJoyClawState rejected a path inside JoyClaw's state")
		}
		lower := filepath.Join(filepath.Dir(appData), "joyclaw", "state", "agents", "main", "sessions", "s.jsonl")
		if underJoyClawState(lower) {
			t.Error("underJoyClawState folded case on POSIX, where JoyClaw and joyclaw are different directories")
		}
	}
}

func TestJoyClawRootOverridesAndPlatformDirs(t *testing.T) {
	tmp := joyclawEnv(t)
	home := filepath.Join(tmp, "home")
	switch runtime.GOOS {
	case "darwin":
		want := filepath.Join(home, "Library", "Application Support", "JoyClaw", "state")
		if got := JoyClawStateDir(); got != want {
			t.Errorf("darwin JoyClawStateDir = %q, want %q", got, want)
		}
	case "windows":
		want := filepath.Join(tmp, "appdata", "JoyClaw", "state")
		if got := JoyClawStateDir(); got != want {
			t.Errorf("windows JoyClawStateDir = %q, want %q", got, want)
		}
		t.Setenv("APPDATA", "")
		fallback := filepath.Join(home, "AppData", "Roaming", "JoyClaw", "state")
		if got := JoyClawStateDir(); got != fallback {
			t.Errorf("APPDATA fallback JoyClawStateDir = %q, want %q", got, fallback)
		}
	default:
		want := filepath.Join(home, ".config", "JoyClaw", "state")
		if got := JoyClawStateDir(); got != want {
			t.Errorf("linux JoyClawStateDir = %q, want %q", got, want)
		}
	}
	t.Setenv("DEJA_JOYCLAW_ROOT", "~/joyclaw-state")
	want := filepath.Join(home, "joyclaw-state")
	if got := JoyClawRoot(); got != want {
		t.Errorf("tilde override JoyClawRoot = %q, want %q", got, want)
	}
	if !JoyClawUnderRoot(filepath.Join(want, "main", "sessions", "s.jsonl")) {
		t.Error("JoyClawUnderRoot rejected a tilde-expanded override path")
	}
	if JoyClawUnderRoot(filepath.Join(want, "main", "sessions")) {
		t.Error("JoyClawUnderRoot accepted a directory without a filename")
	}
	if _, err := ParseJoyClawFile(filepath.Join(want, "main", "sessions", "missing.jsonl")); err == nil {
		t.Error("ParseJoyClawFile succeeded on a missing file")
	}
}

func TestJoyClawDiscoveryAndSidecars(t *testing.T) {
	tmp := joyclawEnv(t)
	root := filepath.Join(tmp, "joyclaw")
	t.Setenv("DEJA_JOYCLAW_ROOT", root)
	first := joyclawSessionPath(root, "main", "synthetic-a")
	second := joyclawSessionPath(root, "creative-design", "synthetic-b")
	upper := joyclawSessionPath(root, "main", "synthetic-upper")
	upper = strings.TrimSuffix(upper, ".jsonl") + ".JSONL"
	sidecar := filepath.Join(root, "main", "sessions", "sessions.json")
	shallow := filepath.Join(root, "main", "loose.jsonl")
	deep := filepath.Join(root, "main", "sessions", "nested", "deep.jsonl")
	for _, p := range []string{first, second, upper, sidecar, shallow, deep} {
		joyclawWrite(t, p, "")
	}
	files := JoyClawSessionFiles()
	slices.Sort(files)
	want := []string{first, second, upper}
	slices.Sort(want)
	if !slices.Equal(files, want) {
		t.Errorf("JoyClawSessionFiles = %v, want %v", files, want)
	}
	if got := JoyClawSidecarFiles(); !slices.Equal(got, []string{sidecar}) {
		t.Errorf("JoyClawSidecarFiles = %v, want [%s]", got, sidecar)
	}
	if JoyClawUnderRoot("") {
		t.Error("JoyClawUnderRoot accepted an empty path")
	}
	if JoyClawUnderRoot(sidecar) || JoyClawUnderRoot(shallow) || JoyClawUnderRoot(deep) {
		t.Error("JoyClawUnderRoot claimed a sidecar, shallow or nested file")
	}
}

func TestJoyClawParsesPiV3Transcript(t *testing.T) {
	tmp := joyclawEnv(t)
	root := filepath.Join(tmp, "joyclaw")
	t.Setenv("DEJA_JOYCLAW_ROOT", root)
	path := joyclawSessionPath(root, "main", "synthetic-basic")
	joyclawWrite(t, path, strings.Join([]string{
		`{"type":"session","version":3,"id":"synthetic-session-id","timestamp":"2026-12-27T10:00:00Z","cwd":"/workspace/demo"}`,
		`{"type":"session_info","id":"si1","parentId":null,"timestamp":"2026-12-27T10:00:01Z","name":"Synthetic title"}`,
		`{"type":"model_change","id":"mc1","parentId":"si1","timestamp":"2026-12-27T10:00:02Z","provider":"openai","modelId":"gpt-5"}`,
		`{"type":"message","id":"u1","parentId":"mc1","timestamp":"2026-12-27T10:00:05Z","message":{"role":"user","content":[{"type":"text","text":"why does the synthetic queue stall"}],"timestamp":1798365605000}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-27T10:00:10Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"private reasoning that stays out"},{"type":"text","text":"the synthetic queue waits on a lock"}],"api":"openai","model":"gpt-5","usage":{"input":5,"output":10},"stopReason":"endTurn","timestamp":1798365610000}}`,
	}, "\n")+"\n")

	ss, err := ParseJoyClawFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d sessions, want 1", len(ss))
	}
	s := ss[0]
	if s.Harness != "joyclaw" || s.ID != "synthetic-session-id" || s.Project != "workspace/demo" || s.Path != path {
		t.Errorf("identity = %+v", s)
	}
	if s.Started.IsZero() || s.Updated.Before(s.Started) || len(s.Messages) != 2 {
		t.Errorf("timestamps/messages = %v/%v, %d msgs", s.Started, s.Updated, len(s.Messages))
	}
	if s.Messages[0].Role != "user" || s.Messages[0].Text != "why does the synthetic queue stall" {
		t.Errorf("first message = %+v", s.Messages[0])
	}
	if s.Messages[1].Role != "assistant" || s.Messages[1].Text != "the synthetic queue waits on a lock" {
		t.Errorf("second message = %+v", s.Messages[1])
	}
	if strings.Contains(s.Messages[1].Text, "private reasoning") {
		t.Error("thinking block leaked into assistant speech")
	}
	if s.Model == nil || s.Model.ID != "gpt-5" {
		t.Errorf("model = %+v, want gpt-5", s.Model)
	}
	if got := LoadJoyClaw(); len(got) != 1 || got[0].ID != s.ID {
		t.Errorf("LoadJoyClaw = %+v", got)
	}
}

func TestJoyClawToolCallResultPairingAndOrphanResult(t *testing.T) {
	tmp := joyclawEnv(t)
	root := filepath.Join(tmp, "joyclaw")
	t.Setenv("DEJA_JOYCLAW_ROOT", root)
	path := joyclawSessionPath(root, "main", "synthetic-tools")
	joyclawWrite(t, path, strings.Join([]string{
		`{"type":"session","version":3,"id":"synthetic-tools","timestamp":"2026-12-27T11:00:00Z","cwd":"/workspace/demo"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-12-27T11:00:01Z","message":{"role":"user","content":[{"type":"text","text":"check the synthetic build"}]}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-27T11:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"running the synthetic check"},{"type":"toolCall","id":"call_1","name":"bash","arguments":{"command":"make synthetic-check"}},{"type":"toolCall","id":"call_2","name":"read","arguments":{"path":"/workspace/demo/synthetic.txt"}}]}}`,
		`{"type":"message","id":"t1","parentId":"a1","timestamp":"2026-12-27T11:00:03Z","message":{"role":"toolResult","toolCallId":"call_1","toolName":"bash","content":[{"type":"text","text":"synthetic check exited 0"}],"isError":false,"timestamp":1798369203000}}`,
		`{"type":"message","id":"t2","parentId":"a1","timestamp":"2026-12-27T11:00:04Z","message":{"role":"toolResult","toolCallId":"call_orphan","toolName":"bash","content":[{"type":"text","text":"orphan synthetic output"}],"isError":true,"timestamp":1798369204000}}`,
	}, "\n")+"\n")

	ss, err := ParseJoyClawFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d sessions, want 1", len(ss))
	}
	texts := make([]string, 0, len(ss[0].Messages))
	roles := make([]string, 0, len(ss[0].Messages))
	for _, m := range ss[0].Messages {
		roles = append(roles, m.Role)
		texts = append(texts, m.Text)
	}
	if !slices.Contains(texts, "synthetic check exited 0") || !slices.Contains(texts, "orphan synthetic output") {
		t.Errorf("toolResult text missing: %v", texts)
	}
	if !slices.Contains(texts, "/workspace/demo/synthetic.txt") && !slices.Contains(texts, "make synthetic-check") {
		t.Errorf("tool call arguments not indexed: %v", texts)
	}
	if count := strings.Count(strings.Join(roles, ","), RoleToolOutput); count != 2 {
		t.Errorf("tool-output roles = %d, want 2 (%v)", count, roles)
	}
}

func TestJoyClawCompactionBranchAndMetadata(t *testing.T) {
	tmp := joyclawEnv(t)
	root := filepath.Join(tmp, "joyclaw")
	t.Setenv("DEJA_JOYCLAW_ROOT", root)
	path := joyclawSessionPath(root, "main", "synthetic-compaction")
	joyclawWrite(t, path, strings.Join([]string{
		`{"type":"session","version":3,"id":"synthetic-compaction","timestamp":"2026-12-27T12:00:00Z","cwd":"/workspace/demo"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-12-27T12:00:01Z","message":{"role":"user","content":[{"type":"text","text":"first synthetic turn"}]}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-27T12:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"first synthetic answer"}]}}`,
		`{"type":"compaction","id":"c1","parentId":"a1","timestamp":"2026-12-27T12:00:10Z","summary":"SYNTHETIC-COMPACTION earlier work was compacted","firstKeptEntryId":"a1","tokensBefore":1000,"details":{}}`,
		`{"type":"branch_summary","id":"b1","parentId":"u1","timestamp":"2026-12-27T12:00:15Z","fromId":"a1","summary":"SYNTHETIC-BRANCH abandoned branch summary"}`,
		`{"type":"message","id":"u2","parentId":"b1","timestamp":"2026-12-27T12:00:20Z","message":{"role":"user","content":[{"type":"text","text":"second synthetic turn"}]}}`,
		`{"type":"label","id":"l1","parentId":"u2","timestamp":"2026-12-27T12:00:21Z","label":"synthetic-label"}`,
		`{"type":"custom_message","id":"cm1","parentId":"l1","timestamp":"2026-12-27T12:00:22Z","customType":"deja-recall"}`,
		`{"type":"reset_boundary","id":"r1","parentId":"cm1","timestamp":"2026-12-27T12:00:23Z"}`,
	}, "\n")+"\n")

	ss, err := ParseJoyClawFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d sessions, want 1", len(ss))
	}
	var summaries []string
	for _, m := range ss[0].Messages {
		if m.Role == RoleSummary {
			summaries = append(summaries, m.Text)
		}
	}
	want := []string{"SYNTHETIC-COMPACTION earlier work was compacted", "SYNTHETIC-BRANCH abandoned branch summary"}
	if !reflect.DeepEqual(summaries, want) {
		t.Errorf("summaries = %v, want %v", summaries, want)
	}
	if len(ss[0].Messages) != 5 {
		t.Errorf("messages = %d, want 5 (two turns, two summaries, one follow-up)", len(ss[0].Messages))
	}
}

func TestJoyClawSyntheticSourceVsTranslatedFields(t *testing.T) {
	tmp := joyclawEnv(t)
	root := filepath.Join(tmp, "joyclaw")
	t.Setenv("DEJA_JOYCLAW_ROOT", root)
	path := joyclawSessionPath(root, "main", "synthetic-fields")
	joyclawWrite(t, path, strings.Join([]string{
		`{"type":"session","version":3,"id":"synthetic-fields","timestamp":"2026-12-27T13:00:00Z","cwd":"/workspace/fields","parentSession":"/state/agents/main/sessions/parent.jsonl"}`,
		`{"type":"session_info","id":"si1","parentId":null,"timestamp":"2026-12-27T13:00:01Z","name":"Synthetic display name"}`,
		`{"type":"message","id":"u1","parentId":"si1","timestamp":"2026-12-27T13:00:02Z","message":{"role":"user","content":[{"type":"text","text":"synthetic source question"}]}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-27T13:00:03Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"synthetic hidden thought"},{"type":"text","text":"synthetic source answer"},{"type":"image","mimeType":"image/png","data":"SYNTHETIC_BASE64"}]}}`,
		`{"type":"message","id":"t1","parentId":"a1","timestamp":"2026-12-27T13:00:04Z","message":{"role":"toolResult","toolCallId":"call_1","toolName":"bash","content":[{"type":"text","text":"synthetic stdout"}],"isError":false,"details":{"exitCode":0}}}`,
	}, "\n")+"\n")
	sessionsJSON := `{"agent:main:main":{"sessionId":"synthetic-fields","displayName":"Synthetic display name"}}`
	joyclawWrite(t, filepath.Join(root, "main", "sessions", "sessions.json"), sessionsJSON)

	ss, err := ParseJoyClawFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d sessions, want 1", len(ss))
	}
	s := ss[0]
	if s.Harness != "joyclaw" || s.ID != "synthetic-fields" || s.Project != "workspace/fields" {
		t.Errorf("identity = %+v", s)
	}
	all := make([]string, 0, len(s.Messages))
	for _, m := range s.Messages {
		all = append(all, m.Text)
	}
	if !slices.Contains(all, "synthetic source question") || !slices.Contains(all, "synthetic source answer") || !slices.Contains(all, "synthetic stdout") {
		t.Errorf("expected speech and tool output in translated messages: %v", all)
	}
	for _, dropped := range []string{"synthetic hidden thought", "SYNTHETIC_BASE64", "Synthetic display name", "synthetic-label"} {
		if slices.Contains(all, dropped) {
			t.Errorf("source-only field %q leaked into translated text: %v", dropped, all)
		}
	}
	var index map[string]struct {
		SessionID   string `json:"sessionId"`
		DisplayName string `json:"displayName"`
	}
	if err := json.Unmarshal([]byte(sessionsJSON), &index); err != nil {
		t.Fatal(err)
	}
	rec := index["agent:main:main"]
	if rec.SessionID != s.ID || rec.DisplayName == "" {
		t.Errorf("sessions.json index = %+v", rec)
	}
	// Negative guard for the documented decision "Title index is not
	// consumed" (docs/registry/joyclaw.md): a soft Logf here had no
	// discriminating power — a future wiring of displayName (or the equal
	// session_info name) into session.Title still passed. Both promotions
	// must now fail the test; the positive counterpart (the row title is
	// derived from the first user message) is asserted end-to-end by
	// TestJoyClawSessionIsIndexedFromTheRegistry in internal/index.
	if s.Title == rec.DisplayName {
		t.Errorf("sessions.json displayName promoted to session.Title (%q): the title index is not consumed", s.Title)
	}
	if s.Title != "" {
		t.Errorf("joyclaw reader set Title = %q, want empty; titles come from sessionRowTitle at index time, not from the store", s.Title)
	}
}

func TestJoyClawNoHeadMalformedAndOffsetParse(t *testing.T) {
	tmp := joyclawEnv(t)
	root := filepath.Join(tmp, "joyclaw")
	t.Setenv("DEJA_JOYCLAW_ROOT", root)

	headless := joyclawSessionPath(root, "main", "synthetic-no-header")
	joyclawWrite(t, headless, strings.Join([]string{
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-12-27T14:00:01Z","message":{"role":"user","content":[{"type":"text","text":"headless synthetic question"}]}}`,
		`not json at all`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-27T14:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"headless synthetic answer"}]}}`,
	}, "\n")+"\n")
	ss, err := ParseJoyClawFile(headless)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 || ss[0].ID != "synthetic-no-header" || ss[0].Harness != "joyclaw" || ss[0].Project != "joyclaw-main" {
		t.Fatalf("headless parse = %+v", ss)
	}
	if len(ss[0].Messages) != 2 {
		t.Errorf("headless messages = %+v", ss[0].Messages)
	}

	empty := joyclawSessionPath(root, "main", "synthetic-empty")
	joyclawWrite(t, empty, "   \n\t\r\n")
	ss, err = ParseJoyClawFile(empty)
	if err != nil || len(ss) != 0 {
		t.Errorf("whitespace-only parse = %v, %v", ss, err)
	}

	// Append-only incremental parity: the second read replays the header and
	// last model event, then adds only the appended turns.
	inc := joyclawSessionPath(root, "main", "synthetic-incremental")
	first := strings.Join([]string{
		`{"type":"session","version":3,"id":"synthetic-incremental","timestamp":"2026-12-27T15:00:00Z","cwd":"/workspace/inc"}`,
		`{"type":"model_change","id":"mc1","parentId":null,"timestamp":"2026-12-27T15:00:01Z","provider":"openai","modelId":"gpt-5"}`,
		`{"type":"message","id":"u1","parentId":"mc1","timestamp":"2026-12-27T15:00:02Z","message":{"role":"user","content":[{"type":"text","text":"incremental first"}]}}`,
	}, "\n") + "\n"
	appended := strings.Join([]string{
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-12-27T15:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"incremental second"}]}}`,
	}, "\n") + "\n"
	joyclawWrite(t, inc, first)
	before, err := ParseJoyClawFileFromOffset(inc, 0)
	if err != nil || len(before) != 1 || len(before[0].Messages) != 1 {
		t.Fatalf("initial parse = %+v, %v", before, err)
	}
	joyclawWrite(t, inc, first+appended)
	offset := int64(len(first))
	after, err := ParseJoyClawFileFromOffset(inc, offset)
	if err != nil || len(after) != 1 || len(after[0].Messages) != 1 || after[0].Messages[0].Text != "incremental second" {
		t.Fatalf("offset parse = %+v, %v", after, err)
	}
	if after[0].Model == nil || after[0].Model.ID != "gpt-5" {
		t.Errorf("offset parse lost the model event: %+v", after[0].Model)
	}
	whole, err := ParseJoyClawFile(inc)
	if err != nil {
		t.Fatal(err)
	}
	combined := append(append([]model.Message(nil), before[0].Messages...), after[0].Messages...)
	if !reflect.DeepEqual(combined, whole[0].Messages) {
		t.Errorf("initial + tail = %+v differ from whole %+v", combined, whole[0].Messages)
	}
	kind := findKind(t, allHarnesses(), "joyclaw")
	if !kind.Resumes(inc, int64(len(first))) {
		t.Error("Resumes declined a clean append")
	}
	if _, err := kind.ParseFrom(inc, int64(len(first)), 0); err != nil {
		t.Errorf("ParseFrom = %v", err)
	}
}

func TestJoyClawFixtureRegistryParity(t *testing.T) {
	root := filepath.Join("..", "..")
	fixture := filepath.Join(root, "fixtures", "registry", "joyclaw", "agents", "main", "sessions", "reg-joyclaw-001.jsonl")
	ss, err := ParseJoyClawFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	validateRegistrySessions(t, "joyclaw", ss)
	if len(ss) != 1 || ss[0].ID != "reg-joyclaw-001" || ss[0].Harness != "joyclaw" {
		t.Fatalf("fixture parse = %+v", ss)
	}
	for _, want := range []time.Time{time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)} {
		if !ss[0].Started.Equal(want) {
			t.Errorf("Started = %v, want %v", ss[0].Started, want)
		}
	}
}
