package sources

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// autoclawFixture builds a fresh SQLite database from the checked-in synthetic
// SQL script. Every byte in it is invented for the tests — no real account data.
func autoclawFixture(t *testing.T) string {
	t.Helper()
	ResetSQLite3Probe()
	t.Cleanup(ResetSQLite3Probe)
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	sql, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "registry", "autoclaw", "make_runtime.sql"))
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "runtime.sqlite")
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	cmd.Stdin = strings.NewReader(string(sql))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create autoclaw fixture: %v: %s", err, out)
	}
	return db
}

func autoclawSessionByID(t *testing.T, ss []model.Session, id string) model.Session {
	t.Helper()
	for _, s := range ss {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no session %q in %d sessions", id, len(ss))
	return model.Session{}
}

func TestAutoClawParseSyntheticFixture(t *testing.T) {
	db := autoclawFixture(t)
	ss, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 2 {
		t.Fatalf("sessions = %d, want 2 (deleted session skipped)", len(ss))
	}
	alpha := autoclawSessionByID(t, ss, "sess-alpha")
	if alpha.Harness != "autoclaw" || alpha.Path != db || alpha.Title != "Synthetic alpha" {
		t.Errorf("alpha metadata = %+v", alpha)
	}
	if alpha.Project != "synthetic/work-alpha" {
		t.Errorf("alpha project = %q, want synthetic/work-alpha", alpha.Project)
	}
	if alpha.Started.IsZero() || alpha.Updated.Before(alpha.Started) {
		t.Errorf("alpha clocks = %s .. %s", alpha.Started, alpha.Updated)
	}
	// Folded projections: 2 user, 2 assistant, 1 summary, 1 command. The
	// reasoning, answer and tool_call projection rows add no messages.
	roles := map[string]int{}
	for _, m := range alpha.Messages {
		roles[m.Role]++
		if m.Time.IsZero() {
			t.Errorf("unstamped message: %+v", m)
		}
	}
	wantRoles := map[string]int{"user": 1, "assistant": 2, "command": 1, model.RoleSummary: 1}
	for role, want := range wantRoles {
		if roles[role] != want {
			t.Errorf("alpha role %q = %d, want %d (all: %v)", role, roles[role], want, roles)
		}
	}
	if len(alpha.Messages) != 5 {
		t.Errorf("alpha messages = %d, want 5 after folding: %+v", len(alpha.Messages), alpha.Messages)
	}
	if alpha.ToolCalls["exec"] != 1 || alpha.ToolCalls["read"] != 1 {
		t.Errorf("alpha tool calls = %v, want exec=1 read=1", alpha.ToolCalls)
	}
	if alpha.ToolErrors != 1 {
		t.Errorf("alpha tool errors = %d, want 1 (paired failed read)", alpha.ToolErrors)
	}
	if alpha.Tokens == nil || alpha.Tokens.Reasoning == 0 {
		t.Errorf("alpha reasoning tokens = %+v, want estimate from folded reasoning blocks", alpha.Tokens)
	}
	if messagesContain(alpha.Messages, "Inspect the synthetic widget first.") {
		t.Error("reasoning projection leaked into conversational messages")
	}
	if messagesContain(alpha.Messages, "Synthetic context summary") == false {
		t.Error("compaction summary was dropped")
	}

	beta := autoclawSessionByID(t, ss, "sess-beta")
	if beta.ToolCalls["read"] != 0 || beta.ToolErrors != 1 {
		t.Errorf("beta orphan result: calls=%v errors=%d, want calls=0 errors=1", beta.ToolCalls, beta.ToolErrors)
	}
	if len(beta.Messages) != 2 {
		t.Errorf("beta messages = %d, want 2 (malformed and unknown types ignored): %+v", len(beta.Messages), beta.Messages)
	}
	if messagesContain(beta.Messages, "ignored future entry") {
		t.Error("unknown entry_type leaked into messages")
	}
}

func messagesContain(ms []model.Message, text string) bool {
	for _, m := range ms {
		if m.Text == text {
			return true
		}
	}
	return false
}

func TestAutoClawDiscoveryAndMatch(t *testing.T) {
	root := filepath.Join(t.TempDir(), "AutoClaw-official")
	t.Setenv("DEJA_AUTOCLAW_ROOT", root)
	key := "2f3cf10033b5a7454543191655ee4e63638054f200bd984615deb1bfdec12c23"
	accountDB := filepath.Join(root, "accounts", key, "runtime", "runtime.sqlite")
	legacyDB := filepath.Join(root, "runtime", "runtime.sqlite")
	for _, p := range []string{accountDB, legacyDB} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A damaged account must not take down the other stores.
	badDB := filepath.Join(root, "accounts", "not-a-key", "runtime", "corrupt.sqlite")
	if err := os.MkdirAll(filepath.Dir(badDB), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badDB, []byte("SQLite format 3\x00corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	dbs := AutoClawDBs()
	if len(dbs) != 2 {
		t.Fatalf("AutoClawDBs = %v, want 2", dbs)
	}
	for _, p := range []string{accountDB, legacyDB} {
		if !IsAutoClawDB(p) {
			t.Errorf("IsAutoClawDB(%q) = false", p)
		}
	}
	for _, p := range []string{
		badDB,
		filepath.Join(root, "accounts", key, "runtime", "other.sqlite"),
		filepath.Join(root+"-alt", "runtime", "runtime.sqlite"),
	} {
		if IsAutoClawDB(p) {
			t.Errorf("IsAutoClawDB(%q) = true, want false", p)
		}
	}
	// LoadAutoClaw must survive the corrupted account and read nothing from
	// the two tiny placeholder files without panicking.
	_ = LoadAutoClaw()
}

func TestAutoClawDefaultRoot(t *testing.T) {
	channels := []string{"AutoClaw", "AutoClaw-official", "AutoClaw-oversea-official"}
	under := func(base string) []string {
		out := make([]string, len(channels))
		for i, c := range channels {
			out[i] = filepath.Join(base, c)
		}
		return out
	}
	cases := []struct {
		name                     string
		goos, home, appdata, xdg string
		want                     []string
	}{
		{"windows appdata", "windows", "/home/u", `C:\Users\u\AppData\Roaming`, "/home/u/.config",
			under(`C:\Users\u\AppData\Roaming`)},
		{"windows home fallback", "windows", "/home/u", "", "",
			under("/home/u/AppData/Roaming")},
		{"windows empty", "windows", "", "", "", nil},
		{"linux xdg", "linux", "/home/u", "", "/home/u/.config", under("/home/u/.config")},
		{"linux home fallback", "linux", "/home/u", "", "", under("/home/u/.config")},
		{"linux empty", "linux", "", "", "", nil},
		{"darwin application support", "darwin", "/Users/u", "", "",
			under("/Users/u/Library/Application Support")},
		{"darwin empty", "darwin", "", "", "", nil},
	}
	for _, tc := range cases {
		got := autoclawDefaultRoots(tc.goos, tc.home, tc.appdata, tc.xdg)
		if len(got) != len(tc.want) {
			t.Errorf("%s: roots = %v, want %v", tc.name, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: root[%d] = %q, want %q", tc.name, i, got[i], tc.want[i])
			}
		}
	}
	if autoclawAccountKey("2f3cf10033b5a7454543191655ee4e63638054f200bd984615deb1bfdec12c23") != true ||
		autoclawAccountKey("short") || autoclawAccountKey(strings.Repeat("z", 64)) {
		t.Error("autoclawAccountKey misclassified a key")
	}
}

func TestAutoClawMissingAndCorruptStores(t *testing.T) {
	if ss, err := ParseAutoClawDB(filepath.Join(t.TempDir(), "absent.sqlite")); err != nil || len(ss) != 0 {
		t.Errorf("missing store = %v, %v", ss, err)
	}
	empty := filepath.Join(t.TempDir(), "runtime.sqlite")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ss, err := ParseAutoClawDB(empty); err != nil || len(ss) != 0 {
		t.Errorf("empty store = %v, %v", ss, err)
	}
	// A store sqlite3 refuses is reported rather than read as an empty one: a
	// schema probe that cannot run answers true, the way devin's does, so the
	// error surfaces here instead of the account looking like it held no
	// conversation at all.
	corrupt := filepath.Join(t.TempDir(), "runtime.sqlite")
	if err := os.WriteFile(corrupt, []byte("SQLite format 3\x00corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ss, err := ParseAutoClawDB(corrupt); err == nil || len(ss) != 0 {
		t.Errorf("corrupt store = %v, %v, want an error and no sessions", ss, err)
	}
	if !SQLite3Available() {
		return
	}
	// A valid SQLite file with no AutoClaw tables is a different schema, not a crash.
	other := filepath.Join(t.TempDir(), "runtime.sqlite")
	if out, err := exec.CommandContext(t.Context(), "sqlite3", other, "create table unrelated(id);").CombinedOutput(); err != nil {
		t.Fatalf("create unrelated schema: %v: %s", err, out)
	}
	if ss, err := ParseAutoClawDB(other); err != nil || len(ss) != 0 {
		t.Errorf("unrelated schema = %v, %v", ss, err)
	}
}

func TestAutoClawSinceAndIncrementalWatermark(t *testing.T) {
	db := autoclawFixture(t)
	all, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("full parse = %d sessions, want 2", len(all))
	}
	// A watermark after both sessions returns none.
	none, err := ParseAutoClawDBSince(db, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Errorf("since 2027 = %d sessions, want 0", len(none))
	}
	// The store must be claimed by a FileKind under the configured root.
	root := t.TempDir()
	t.Setenv("DEJA_AUTOCLAW_ROOT", root)
	claimed := filepath.Join(root, "accounts", "2f3cf10033b5a7454543191655ee4e63638054f200bd984615deb1bfdec12c23", "runtime", "runtime.sqlite")
	if mkErr := os.MkdirAll(filepath.Dir(claimed), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	if wrErr := os.WriteFile(claimed, []byte("synthetic"), 0o600); wrErr != nil {
		t.Fatal(wrErr)
	}
	// A watermark before both returns whole sessions, not tails.
	since, err := ParseAutoClawDBSince(db, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(since) != 2 {
		t.Fatalf("since 2026 = %d sessions, want 2", len(since))
	}
	for _, s := range since {
		full := autoclawSessionByID(t, all, s.ID)
		if len(s.Messages) != len(full.Messages) {
			t.Errorf("incremental %s held %d messages, full held %d", s.ID, len(s.Messages), len(full.Messages))
		}
	}
	kind, ok := KindForPathKind(claimed)
	if !ok || !kind.IsDBBacked() || kind.ParseFrom == nil {
		t.Fatalf("registry kind for %q = %+v, %v", db, kind, ok)
	}
	// An incremental pass on a changed DB sees the appended turn.
	appendSQL := `insert into neutral_session_entries values ` +
		`('sess-beta','run-b1:request:2',null,8,'run-b1','request','{"data":{"text":"synthetic follow-up"}}','2026-12-02T11:05:00.000Z');`
	if out, cmdErr := exec.CommandContext(t.Context(), "sqlite3", db, appendSQL).CombinedOutput(); cmdErr != nil {
		t.Fatalf("append row: %v: %s", cmdErr, out)
	}
	updated, err := kind.ParseFrom(db, 0, time.Date(2026, 12, 2, 11, 4, 0, 0, time.UTC).UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	beta := autoclawSessionByID(t, updated, "sess-beta")
	if !messagesContain(beta.Messages, "synthetic follow-up") {
		t.Errorf("appended turn not seen in incremental parse: %+v", beta.Messages)
	}
}

func TestAutoClawHelperBranches(t *testing.T) {
	// String and block content shapes, empty content, and an assistant with
	// only reasoning must not panic or emit duplicate text.
	d := autoclawAssistantData{Content: []byte(`"plain string"`), Text: "fallback"}
	if got := autoclawAssistantText(d); got != "plain string" {
		t.Errorf("string content = %q", got)
	}
	d = autoclawAssistantData{Content: []byte(`[{"type":"reasoning","text":"thought"},{"type":"text","text":"answer"}]`)}
	if got := autoclawAssistantText(d); got != "answer" {
		t.Errorf("block content = %q", got)
	}
	if got := autoclawAssistantReasoning(d.Content); got != "thought" {
		t.Errorf("reasoning = %q", got)
	}
	d = autoclawAssistantData{Content: []byte(`null`), Text: "fallback"}
	if got := autoclawAssistantText(d); got != "fallback" {
		t.Errorf("null content = %q", got)
	}
	if got := autoclawShellCommand(autoclawToolCall{Name: "read", Input: []byte(`{"path":"x"}`)}); got != "" {
		t.Errorf("non-exec command = %q", got)
	}
	if got := autoclawShellCommand(autoclawToolCall{Name: "exec", Input: []byte(`{"command":"echo hi"}`)}); got != "echo hi" {
		t.Errorf("exec command = %q", got)
	}
	if got := autoclawShellCommand(autoclawToolCall{Name: "exec", Input: []byte(`{bad`)}); got != "" {
		t.Errorf("bad exec input = %q", got)
	}
}

// A soft-deleted session keeps its entry rows: AutoClaw marks the deletion on
// work_sessions and never removes the turns it committed. The reader must
// leave the whole conversation out of the index, in the full read and in the
// since read alike.
func TestAutoClawSoftDeletedSessionIsNotIndexed(t *testing.T) {
	db := autoclawFixture(t)
	// Give the deleted session entries, as the app leaves them behind.
	sql := `insert into neutral_session_entries values ` +
		`('sess-gone','run-g1:request',null,1,'run-g1','request','{"data":{"text":"synthetic deleted turn"}}','2026-12-03T12:00:30.000Z');`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("insert deleted entry: %v: %s", err, out)
	}
	ss, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ss {
		if s.ID == "sess-gone" {
			t.Errorf("the soft-deleted session was indexed: %+v", s)
		}
	}
	if len(ss) != 2 {
		t.Errorf("sessions = %d, want the 2 live ones", len(ss))
	}
	// The since read must skip it too: its entries are newer than the
	// watermark, so only the deleted_at guard keeps it out.
	since, err := ParseAutoClawDBSince(db, time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range since {
		if s.ID == "sess-gone" {
			t.Errorf("the soft-deleted session came back in the since read: %+v", s)
		}
	}
}

// A rename or a workspace change writes no entry row, so the since cursor
// that only asks for new entries never hears of it and the session keeps the
// title the index already holds. work_sessions.updated_at is the other clock
// the store moves, so it is a candidate too — and the session comes back
// whole, not as a tail.
func TestAutoClawSincePicksUpAMetadataOnlyChange(t *testing.T) {
	db := autoclawFixture(t)
	// A rename of a session whose entries are all older than the watermark.
	sql := `update work_sessions set title='Renamed synthetic beta',` +
		` updated_at='2026-12-04T00:00:00.000Z' where session_id='sess-beta';`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("rename: %v: %s", err, out)
	}
	since, err := ParseAutoClawDBSince(db, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	beta := autoclawSessionByID(t, since, "sess-beta")
	if beta.Title != "Renamed synthetic beta" {
		t.Errorf("the renamed title = %q, want the new one", beta.Title)
	}
	full, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	want := autoclawSessionByID(t, full, "sess-beta")
	if len(beta.Messages) != len(want.Messages) {
		t.Errorf("the since read held %d messages, the full read %d: a metadata change must not read as a tail",
			len(beta.Messages), len(want.Messages))
	}
}

// The entry id is the store's own identity of a committed turn, and it is
// unique inside a session. A replayed WAL version or a duplicated row hands
// the same (session, entry) back, and applying it twice would add a second
// user message, a second compaction summary, or a second tool failure for one
// call.
func TestAutoClawDuplicateEntriesAreAppliedOnce(t *testing.T) {
	db := autoclawFixture(t)
	// The same request row again under a different sequence number, and the
	// same failed tool_result row again.
	sql := `insert into neutral_session_entries values ` +
		`('sess-beta','run-b1:request',null,20,'run-b1','request','{"data":{"text":"explain synthetic state"}}','2026-12-02T11:00:01.000Z'),` +
		`('sess-beta','run-b1:tool_result:orphan',null,21,'run-b1','tool_result','{"data":{"toolCallId":"call-orphan","toolName":"read","status":"error","error":{"code":"missing","message":"orphan result"}}}','2026-12-02T11:00:03.000Z'),` +
		`('sess-alpha','run-a1:compact:synthetic',null,22,'run-a1','compaction','{"data":{"summary":"Synthetic context summary"}}','2026-12-01T10:00:08.000Z');`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("insert duplicates: %v: %s", err, out)
	}
	ss, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	alpha := autoclawSessionByID(t, ss, "sess-alpha")
	beta := autoclawSessionByID(t, ss, "sess-beta")
	users, summaries := 0, 0
	for _, m := range alpha.Messages {
		if m.Role == model.RoleSummary {
			summaries++
		}
	}
	for _, m := range beta.Messages {
		if m.Role == "user" {
			users++
		}
	}
	if users != 1 {
		t.Errorf("the duplicated request row produced %d user messages, want 1", users)
	}
	if summaries != 1 {
		t.Errorf("the duplicated compaction row produced %d summaries, want 1", summaries)
	}
	if beta.ToolErrors != 1 {
		t.Errorf("the duplicated tool_result row charged %d tool errors, want 1", beta.ToolErrors)
	}
}

// The entry id is unique only inside one session, so the idempotency key is
// the (session_id, entry_id) pair (autoclawEntryKey, autoclaw.go). A real store
// hands the same entry id to two different sessions — two runs whose first
// request both commit as "<run>:request" — and only the pair keeps them apart.
// Deduping on the entry id alone would let the alphabetically-first session's
// row mark that id seen and silently drop the second session's whole turn.
//
// This is the guard for the pair dimension, not for the within-session dedupe
// the fix shares with the prior code: every duplicate above collides on the
// entry id alone too, so reverting the key to entry-id-only (the shape before
// the pair) loses sess-kb here while those cases stay green. It is a guard
// test (it also passes on the pre-pair code where request rows were never
// deduped at all), and its power is that the entry-id-only mutation goes red.
func TestAutoClawEntryDedupeIsScopedToItsSession(t *testing.T) {
	db := autoclawFixture(t)
	// Two live sessions, neither in the base fixture, each committing one
	// request row under the SAME entry id. Only the session component can
	// tell the two rows apart.
	sql := `insert into work_sessions values
	  ('sess-ka','2026-12-05T00:00:00.000Z','2026-12-05T00:00:01.000Z','Synthetic ka','',null,'o','w1'),
	  ('sess-kb','2026-12-05T00:00:00.000Z','2026-12-05T00:00:01.000Z','Synthetic kb','',null,'o','w2');
insert into neutral_session_entries values
  ('sess-ka','shared:request',null,1,'ka','request','{"data":{"text":"synthetic ka turn"}}','2026-12-05T00:00:01.000Z'),
  ('sess-kb','shared:request',null,1,'kb','request','{"data":{"text":"synthetic kb turn"}}','2026-12-05T00:00:01.000Z');`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("insert shared-entry sessions: %v: %s", err, out)
	}
	ss, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	ka := autoclawSessionByID(t, ss, "sess-ka")
	kb := autoclawSessionByID(t, ss, "sess-kb")
	if !messagesContain(ka.Messages, "synthetic ka turn") {
		t.Errorf("sess-ka lost its turn under the shared entry id: %+v", ka.Messages)
	}
	if !messagesContain(kb.Messages, "synthetic kb turn") {
		t.Errorf("sess-kb lost its turn under the shared entry id: an entry-id-only key dropped it: %+v", kb.Messages)
	}
}

// The model a turn ran on is named by the request and the assistant rows. The
// last non-empty one is the session's model: a row without a model leaves what
// an earlier row recorded.
func TestAutoClawModelComesFromTheLastNonEmptyRow(t *testing.T) {
	db := autoclawFixture(t)
	ss, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	alpha := autoclawSessionByID(t, ss, "sess-alpha")
	if alpha.Model == nil {
		t.Fatal("the session recorded no model")
	}
	if alpha.Model.ID != "synthetic-model-last" {
		t.Errorf("alpha model = %q, want the last non-empty one", alpha.Model.ID)
	}
	beta := autoclawSessionByID(t, ss, "sess-beta")
	if beta.Model == nil || beta.Model.ID != "synthetic-model-beta" {
		t.Errorf("beta model = %+v, want synthetic-model-beta", beta.Model)
	}
}

func TestAutoClawRootOverrides(t *testing.T) {
	// ZWORK_USER_DATA is the app's own channel override, used when
	// DEJA_AUTOCLAW_ROOT is unset.
	t.Setenv("DEJA_AUTOCLAW_ROOT", "")
	t.Setenv("ZWORK_USER_DATA", "/tmp/synthetic/zwork-data")
	if got := AutoClawRoots(); len(got) != 1 || got[0] != filepath.FromSlash("/tmp/synthetic/zwork-data") {
		t.Errorf("AutoClawRoots with ZWORK_USER_DATA = %v", got)
	}
	t.Setenv("DEJA_AUTOCLAW_ROOT", "~/synthetic-autoclaw")
	want := []string{filepath.Join(Home(), "synthetic-autoclaw")}
	if got := AutoClawRoots(); len(got) != 1 || got[0] != want[0] {
		t.Errorf("AutoClawRoots with tilde override = %v, want %v", got, want)
	}
	// The override is normalized to the platform's path shape, the same way
	// every other root override is (GjcRoot, KiloRoots): a ZWORK_USER_DATA
	// written with slashes and a redundant separator — the shape the app's
	// own bootstrap passes on — has to equal what filepath.Join under the
	// root produces. Unnormalized, the raw forward-slash string never matches
	// a native Windows join and the root's own children stop resolving.
	t.Setenv("DEJA_AUTOCLAW_ROOT", "")
	t.Setenv("ZWORK_USER_DATA", "/tmp/synthetic//zwork-data/")
	want = []string{filepath.FromSlash("/tmp/synthetic/zwork-data")}
	if got := AutoClawRoots(); len(got) != 1 || got[0] != want[0] {
		t.Errorf("AutoClawRoots with unnormalized ZWORK_USER_DATA = %v, want %v", got, want)
	}
}

// autoclawHermeticEnv pins the platform user-data bases (and clears the
// overrides) so the default channel roots resolve under a temp directory.
func autoclawHermeticEnv(t *testing.T) []string {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_AUTOCLAW_ROOT", "")
	t.Setenv("ZWORK_USER_DATA", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg-config"))
	t.Setenv("APPDATA", filepath.Join(tmp, "appdata"))
	roots := AutoClawRoots()
	if len(roots) != 3 {
		t.Fatalf("AutoClawRoots = %v, want the three channel roots", roots)
	}
	return roots
}

// Discovery spans all three channel roots: every account store and legacy
// store under each root is found, the 64-hex account-key guard applies under
// each root, siblings outside the three channels are rejected, and the order
// stays newest-first with a path tie-break.
func TestAutoClawScansAllChannelRoots(t *testing.T) {
	roots := autoclawHermeticEnv(t)
	keyA := "2f3cf10033b5a7454543191655ee4e63638054f200bd984615deb1bfdec12c23"
	keyB := "7e82c591b451d576d511b8adfcbbd440bbc0db00a1a7a4b6b1749070aa55ede5"
	rootA, rootB := roots[0], roots[2]
	dbA := filepath.Join(rootA, "accounts", keyA, "runtime", "runtime.sqlite")
	dbB := filepath.Join(rootB, "accounts", keyB, "runtime", "runtime.sqlite")
	legacyB := filepath.Join(rootB, "runtime", "runtime.sqlite")
	badKeyA := filepath.Join(rootA, "accounts", "not-a-key", "runtime", "runtime.sqlite")
	badKeyB := filepath.Join(rootB, "accounts", "short", "runtime", "runtime.sqlite")
	for _, p := range []string{dbA, dbB, legacyB, badKeyA, badKeyB} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for p, at := range map[string]time.Time{
		dbA:     t0.Add(time.Hour),
		dbB:     t0.Add(2 * time.Hour),
		legacyB: t0.Add(3 * time.Hour),
	} {
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	dbs := AutoClawDBs()
	want := []string{legacyB, dbB, dbA}
	if len(dbs) != len(want) {
		t.Fatalf("AutoClawDBs = %v, want %v", dbs, want)
	}
	for i := range want {
		if dbs[i] != want[i] {
			t.Errorf("AutoClawDBs[%d] = %q, want %q (full: %v)", i, dbs[i], want[i], dbs)
		}
	}
	// Equal mtimes fall back to path order so the list is stable.
	at := t0.Add(4 * time.Hour)
	_ = os.Chtimes(dbA, at, at)
	_ = os.Chtimes(dbB, at, at)
	_ = os.Chtimes(legacyB, at, at)
	dbs = AutoClawDBs()
	for i := 1; i < len(dbs); i++ {
		if dbs[i-1] > dbs[i] {
			t.Errorf("equal-mtime order = %v, want path order", dbs)
			break
		}
	}
	for _, p := range []string{dbA, dbB, legacyB} {
		if !IsAutoClawDB(p) {
			t.Errorf("IsAutoClawDB(%q) = false, want true across channel roots", p)
		}
	}
	base := filepath.Dir(rootA)
	for _, p := range []string{
		badKeyA,
		badKeyB,
		filepath.Join(base, "AutoClaw-beta", "accounts", keyA, "runtime", "runtime.sqlite"),
		filepath.Join(rootA+"-alt", "accounts", keyA, "runtime", "runtime.sqlite"),
		filepath.Join(rootA, "accounts", keyA, "runtime", "other.sqlite"),
	} {
		if IsAutoClawDB(p) {
			t.Errorf("IsAutoClawDB(%q) = true, want false", p)
		}
	}
	_ = LoadAutoClaw()
}

// A corrupt store in one channel root must not stop the other roots from
// being read: the valid account store in a second root still yields its
// sessions.
func TestAutoClawCorruptRootDoesNotBlockSecondRoot(t *testing.T) {
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	ResetSQLite3Probe()
	t.Cleanup(ResetSQLite3Probe)
	roots := autoclawHermeticEnv(t)
	keyBad := "2f3cf10033b5a7454543191655ee4e63638054f200bd984615deb1bfdec12c23"
	keyGood := "7e82c591b451d576d511b8adfcbbd440bbc0db00a1a7a4b6b1749070aa55ede5"
	badDB := filepath.Join(roots[0], "accounts", keyBad, "runtime", "runtime.sqlite")
	goodDB := filepath.Join(roots[2], "accounts", keyGood, "runtime", "runtime.sqlite")
	for _, p := range []string{badDB, goodDB} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(badDB, []byte("SQLite format 3\x00corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "registry", "autoclaw", "make_runtime.sql"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sqlite3", goodDB)
	cmd.Stdin = strings.NewReader(string(sql))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create autoclaw fixture: %v: %s", err, out)
	}
	if dbs := AutoClawDBs(); len(dbs) != 2 {
		t.Fatalf("AutoClawDBs = %v, want both the corrupt and valid stores", dbs)
	}
	ss := LoadAutoClaw()
	if len(ss) != 2 {
		t.Fatalf("LoadAutoClaw = %d sessions, want the 2 from the valid second root", len(ss))
	}
	if _, ok := func() (model.Session, bool) {
		for _, s := range ss {
			if s.ID == "sess-alpha" {
				return s, true
			}
		}
		return model.Session{}, false
	}(); !ok {
		t.Fatalf("sess-alpha missing from second-root store: %v", ss)
	}
}

func TestAutoClawDiscoverySkipsMissingAndEmptyStores(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_AUTOCLAW_ROOT", root)
	// Empty account store, a stray runtime directory and a non-directory
	// entry are all skipped without error.
	empty := filepath.Join(root, "accounts", "2f3cf10033b5a7454543191655ee4e63638054f200bd984615deb1bfdec12c23", "runtime", "runtime.sqlite")
	if err := os.MkdirAll(filepath.Dir(empty), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(root, "accounts", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "runtime", "notes.txt")
	if err := os.MkdirAll(filepath.Dir(stray), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stray, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "accounts", "plain-file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if dbs := AutoClawDBs(); len(dbs) != 0 {
		t.Errorf("AutoClawDBs = %v, want none for empty stores", dbs)
	}
	if IsAutoClawDB("") || IsAutoClawDB(filepath.Join(root, "runtime", "other.txt")) {
		t.Error("path shape accepted a non-store")
	}
	// A relative runtime path under a differently-rooted tree is not ours.
	if autoclawDBPath(filepath.Join(root, "runtime", "runtime.sqlite"), root+"-alt") {
		t.Error("sibling root claimed the legacy store")
	}
}

func TestAutoClawEntryDecodeEdges(t *testing.T) {
	// Each branch of the entry decoder that a damaged or unusual row can hit:
	// missing request text, empty assistant tool call, tool_call without an
	// id, malformed payloads, a failure status with no error body, a failure
	// body with no status, and a null content array.
	db := autoclawFixture(t)
	rows := []string{
		`('sess-beta','e1',null,8,'run-b1','request','{"data":{"text":"","effectivePrompt":""}}','2026-12-02T11:10:00.000Z')`,
		`('sess-beta','e2',null,9,'run-b1','request','not json','2026-12-02T11:10:01.000Z')`,
		`('sess-beta','e3',null,10,'run-b1','assistant','{"data":{"content":[{"type":"text","text":"build"}],"toolCalls":[{"name":"","id":""}]}}','2026-12-02T11:10:02.000Z')`,
		`('sess-beta','e4',null,11,'run-b1','assistant','bad json','2026-12-02T11:10:03.000Z')`,
		`('sess-beta','e5',null,12,'run-b1','assistant','{"data":{"content":null,"text":""}}','2026-12-02T11:10:04.000Z')`,
		`('sess-beta','e6',null,13,'run-b1','tool_call','{"data":{"toolCallId":"","toolName":"exec"}}','2026-12-02T11:10:05.000Z')`,
		`('sess-beta','e7',null,14,'run-b1','tool_call','bad json','2026-12-02T11:10:06.000Z')`,
		`('sess-beta','e8',null,15,'run-b1','tool_call','{"data":{"toolCallId":"lone","toolName":"exec","input":{"command":"echo lone"}}}','2026-12-02T11:10:07.000Z')`,
		`('sess-beta','e9',null,16,'run-b1','tool_result','bad json','2026-12-02T11:10:08.000Z')`,
		`('sess-beta','e10',null,17,'run-b1','tool_result','{"data":{"toolCallId":"lone","status":"error","error":null}}','2026-12-02T11:10:09.000Z')`,
		`('sess-beta','e11',null,18,'run-b1','tool_result','{"data":{"toolCallId":"","status":"failed","error":{"message":"no click"}}}','2026-12-02T11:10:10.000Z')`,
		`('sess-beta','e12',null,19,'run-b1','compaction','bad json','2026-12-02T11:10:11.000Z')`,
		`('sess-beta','e13',null,20,'run-b1','compaction','{"data":{"summary":"   "}}','2026-12-02T11:10:12.000Z')`,
		`('sess-beta','   ',null,21,'run-b1','request','{}','2026-12-02T11:10:13.000Z')`,
		`('','e14',null,22,'run-b1','request','{}','2026-12-02T11:10:14.000Z')`,
		`('sess-beta','e15',null,23,'run-b1','answer','{"data":{"text":"ignored answer projection"}}','2026-12-02T11:10:15.000Z')`,
		`('sess-beta','e16',null,24,'run-b1','reasoning','{"data":{"text":"ignored reasoning projection"}}','2026-12-02T11:10:16.000Z')`,
	}
	sql := `insert into neutral_session_entries values ` + strings.Join(rows, ",") + `;`
	if out, cmdErr := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); cmdErr != nil {
		t.Fatalf("insert synthetic rows: %v: %s", cmdErr, out)
	}
	ss, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	beta := autoclawSessionByID(t, ss, "sess-beta")
	if !messagesContain(beta.Messages, "build") || !messagesContain(beta.Messages, "echo lone") {
		t.Errorf("valid edge rows lost: %+v", beta.Messages)
	}
	if beta.ToolCalls["exec"] != 1 {
		t.Errorf("lone exec call counted %d times, want 1: %v", beta.ToolCalls["exec"], beta.ToolCalls)
	}
	if beta.ToolErrors != 3 {
		t.Errorf("beta tool errors = %d, want 3 (orphan + status error + error message)", beta.ToolErrors)
	}
	if messagesContain(beta.Messages, "ignored answer projection") || messagesContain(beta.Messages, "ignored reasoning projection") {
		t.Error("projection rows leaked into messages")
	}
	// A session with metadata but no entries is skipped from the parse result.
	sql = `insert into work_sessions(session_id, created_at, updated_at, title, deleted_at) values ('sess-empty','2026-12-05T00:00:00.000Z','2026-12-05T00:00:01.000Z','Empty',null);`
	if out, cmdErr := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); cmdErr != nil {
		t.Fatalf("insert empty session: %v: %s", cmdErr, out)
	}
	ss, err = ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ss {
		if s.ID == "sess-empty" {
			t.Fatal("empty session with no messages was returned")
		}
	}
}

func TestAutoClawUnreadableStoreReturnsSchemaError(t *testing.T) {
	// A database whose schema advertises AutoClaw tables but whose query
	// fails must surface an error rather than look empty.
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	db := filepath.Join(t.TempDir(), "runtime.sqlite")
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db,
		"create table work_sessions(session_id text, created_at text, updated_at text, title text, deleted_at text);"+
			"create table neutral_session_entries(session_id text, entry_id text, session_seq integer, entry_type text, payload text, committed_at text);").CombinedOutput(); err != nil {
		t.Fatalf("create partial schema: %v: %s", err, out)
	}
	// work_workspace_folders and work_runs do not exist, so the metadata
	// query fails and the error reaches the caller.
	if _, err := ParseAutoClawDB(db); err == nil {
		t.Fatal("partial schema returned no error")
	}
}
