package sources

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// officeaceTestEnv isolates every store variable the OfficeAce reader uses.
// The registry-backed install lookup is neutralised too so the tests stay
// hermetic on a machine that really has a portable OfficeAce install: each
// test that exercises discovery injects its own answer.
func officeaceTestEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_OFFICEACE_ROOT", "")
	t.Setenv("OFFICE_CLAW_DATA_DIR", "")
	t.Setenv("DEJA_HOME_ROOTS", "")
	prevInstallDir := officeAceInstallDir
	officeAceInstallDir = func() string { return "" }
	t.Cleanup(func() { officeAceInstallDir = prevInstallDir })
	return home
}

func officeaceEvent(seq int64, ts int64, turn, kind string, payload map[string]any) officeAceEnvelope {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return officeAceEnvelope{
		Type:            "conversation.event",
		ProtocolVersion: 1,
		ThreadID:        "thread_officeace_synthetic",
		TurnID:          turn,
		Seq:             seq,
		EventID:         "evt-" + turn + "-" + strconv.FormatInt(seq, 10),
		Timestamp:       ts,
		Kind:            kind,
		Payload:         raw,
	}
}

// officeaceEventOfThread returns ev stamped with threadID, so a fixture whose
// thread.json names a specific thread stays consistent with its envelope.
func officeaceEventOfThread(threadID string, ev officeAceEnvelope) officeAceEnvelope {
	ev.ThreadID = threadID
	return ev
}

func officeaceWriteShard(t *testing.T, dir, base string, events ...officeAceEnvelope) string {
	t.Helper()
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, base)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func officeaceMessages(s model.Session) map[string][]string {
	out := map[string][]string{}
	for _, m := range s.Messages {
		out[m.Role] = append(out[m.Role], m.Text)
	}
	return out
}

// The core regression: incremental stream text and append thinking chunks are
// concatenated in seq order across shards, parallel tool_use/tool_result pairs
// are matched by toolCallId, and done's usage feeds s.Tokens.
func TestOfficeAceParsesShardsInSeqOrder(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-thread-hash")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, officeAceThreadFile),
		[]byte(`{"threadId":"thread_officeace_synthetic","epoch":0,"headV":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Shards are written out of order (5-9 before 1-4) to prove seq, not
	// filename or array position, orders the replay.
	shard2 := officeaceWriteShard(t, dir, "6-11.json",
		officeaceEvent(6, 1790000005000, "turn-1", "agent.message", map[string]any{
			"type": "system_info", "content": `{"type":"thinking","text":"second half","mergeStrategy":"append"}`,
		}),
		officeaceEvent(7, 1790000006000, "turn-1", "agent.message", map[string]any{
			"type": "tool_result", "toolCallId": "call-b", "content": "result-b",
		}),
		officeaceEvent(8, 1790000006100, "turn-1", "agent.message", map[string]any{
			"type": "tool_result", "toolCallId": "call-a", "content": "result-a",
		}),
		officeaceEvent(9, 1790000007000, "turn-1", "agent.message", map[string]any{
			"type": "text", "origin": "stream", "content": "done.",
		}),
		officeaceEvent(10, 1790000008000, "turn-1", "agent.message", map[string]any{
			"type": "done", "metadata": map[string]any{
				"provider": "synthetic-provider", "model": "synthetic-model",
				"usage": map[string]any{"inputTokens": 200, "outputTokens": 40},
			},
		}),
		officeaceEvent(11, 1790000009000, "turn-1", "turn.finished", map[string]any{"status": "completed"}),
	)
	shard1 := officeaceWriteShard(t, dir, "1-5.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "synthetic question"}),
		officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{
			"type": "system_info", "content": `{"type":"thinking","text":"first half","mergeStrategy":"append"}`,
		}),
		officeaceEvent(3, 1790000003000, "turn-1", "agent.message", map[string]any{
			"type": "text", "origin": "stream", "content": "synthetic ",
			"metadata": map[string]any{"provider": "synthetic-provider", "model": "synthetic-model"},
		}),
		officeaceEvent(4, 1790000004000, "turn-1", "agent.message", map[string]any{
			"type": "tool_use", "toolCallId": "call-a", "toolName": "bash", "toolInput": map[string]any{"command": "echo a"},
		}),
		officeaceEvent(5, 1790000004100, "turn-1", "agent.message", map[string]any{
			"type": "tool_use", "toolCallId": "call-b", "toolName": "grep", "toolInput": map[string]any{"pattern": "b"},
		}),
	)
	// A retry carrying the same seq and eventId is the same event.
	retry := officeaceEvent(3, 1790000003000, "turn-1", "agent.message", map[string]any{
		"type": "text", "origin": "stream", "content": "synthetic ",
	})
	if err := os.WriteFile(filepath.Join(dir, "3-3.json"),
		[]byte("["+mustOfficeAceJSON(retry)+"]"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, target := range []string{shard1, shard2} {
		ss, err := ParseOfficeAceShard(target)
		if err != nil || len(ss) != 1 {
			t.Fatalf("ParseOfficeAceShard(%s) = %v, %d sessions", target, err, len(ss))
		}
		s := ss[0]
		if s.Harness != "officeace" || s.ID != "synthetic-thread-hash" {
			t.Fatalf("harness/id = %q/%q", s.Harness, s.ID)
		}
		msg := officeaceMessages(s)
		if want := []string{"synthetic question"}; !reflect.DeepEqual(msg[model.RoleUser], want) {
			t.Errorf("user = %v, want %v", msg[model.RoleUser], want)
		}
		if want := []string{"first halfsecond half", "synthetic done."}; !reflect.DeepEqual(msg[model.RoleAssistant], want) {
			t.Errorf("assistant = %v, want %v", msg[model.RoleAssistant], want)
		}
		if want := []string{"result-a", "result-b"}; !reflect.DeepEqual(msg[model.RoleToolOutput], want) {
			t.Errorf("tool output = %v, want %v (call order must follow tool_use)", msg[model.RoleToolOutput], want)
		}
		if s.ToolCalls["bash"] != 1 || s.ToolCalls["grep"] != 1 || s.ToolErrors != 0 {
			t.Errorf("tool calls = %v errors=%d", s.ToolCalls, s.ToolErrors)
		}
		if s.Model == nil || s.Model.Provider != "synthetic-provider" || s.Model.ID != "synthetic-model" {
			t.Errorf("model = %+v", s.Model)
		}
		if s.Tokens == nil || s.Tokens.Input != 200 || s.Tokens.Output != 40 {
			t.Errorf("tokens = %+v", s.Tokens)
		}
		if s.Started.IsZero() || s.Updated.Before(s.Started) {
			t.Errorf("clock started=%v updated=%v", s.Started, s.Updated)
		}
		if s.Started.After(time.UnixMilli(1790000001000)) {
			t.Errorf("started %v after first event", s.Started)
		}
	}
	if got := len(OfficeAceEventFiles()); got != 3 {
		t.Errorf("discovered shards = %d, want 3", got)
	}
	loaded := LoadOfficeAce()
	// The cold load parses each thread directory once: three shards of one
	// thread are three discoveries of the same session, not three sessions.
	if len(loaded) != 1 {
		t.Errorf("LoadOfficeAce = %d sessions, want 1 for a three-shard thread", len(loaded))
	}
	byID := map[string]bool{}
	for _, s := range loaded {
		byID[s.ID] = true
	}
	if len(byID) != 1 || !byID["synthetic-thread-hash"] {
		t.Errorf("LoadOfficeAce returned %d distinct sessions: %v, want one", len(byID), byID)
	}
}

// Two shards of one thread load as exactly one session holding the whole
// conversation; a second thread directory stays a session of its own.
func TestOfficeAceLoadDedupesTwoShardThread(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-two-shard")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, officeAceThreadFile),
		[]byte(`{"threadId":"thread_officeace_synthetic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	officeaceWriteShard(t, dir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "two shard question"}),
		officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "first "}),
	)
	officeaceWriteShard(t, dir, "3-4.json",
		officeaceEvent(3, 1790000003000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "second half"}),
		officeaceEvent(4, 1790000004000, "turn-1", "turn.finished", map[string]any{"status": "completed"}),
	)
	other := filepath.Join(data, officeAceEventsDir, "synthetic-other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	officeaceWriteShard(t, other, "1-1.json",
		officeaceEvent(1, 1790000001000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "the other thread"}),
	)
	if got := len(OfficeAceEventFiles()); got != 3 {
		t.Fatalf("discovered shards = %d, want 3", got)
	}
	loaded := LoadOfficeAce()
	if len(loaded) != 2 {
		t.Fatalf("LoadOfficeAce = %d sessions, want 2 (one per thread directory)", len(loaded))
	}
	byID := map[string]model.Session{}
	for _, s := range loaded {
		byID[s.ID] = s
	}
	if len(byID) != 2 {
		t.Fatalf("session ids = %d distinct, want two", len(byID))
	}
	two := byID["synthetic-two-shard"]
	if got := strings.Join(officeaceMessages(two)[model.RoleAssistant], "|"); got != "first second half" {
		t.Errorf("two-shard assistant = %q, want the whole conversation once", got)
	}
	if got := len(two.Messages); got != 2 {
		t.Errorf("two-shard messages = %d, want user + assistant", got)
	}
}

func mustOfficeAceJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Malformed and orphan events must be isolated, not panic or duplicate bodies.
func TestOfficeAceIsolatesBadShardsAndOrphans(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-robust")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, officeAceThreadFile),
		[]byte(`{"threadId":"thread_officeace_synthetic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-6.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "first question"}),
		officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "answer"}),
		officeaceEvent(3, 1790000003000, "turn-1", "agent.message", map[string]any{"type": "tool_use", "toolCallId": "orphan", "toolName": "bash"}),
		officeaceEvent(4, 1790000004000, "turn-1", "agent.message", map[string]any{"type": "unknown_type", "content": "ignored"}),
		officeaceEvent(6, 1790000005000, "turn-1", "unknown.kind", map[string]any{"content": "ignored"}),
		officeaceEvent(7, 1790000006000, "turn-1", "agent.message", map[string]any{
			"type": "system_info", "content": `{"type":"invocation_metrics","kind":"session_started"}`,
		}),
	)
	// A truncated shard and a stray metadata file must not affect the good one.
	if err := os.WriteFile(filepath.Join(dir, "7-9.json"), []byte(`[{"seq":7,`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.json"), []byte(`not a shard`), 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseOfficeAceShard(shard)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse = %v, %d sessions", err, len(ss))
	}
	msg := officeaceMessages(ss[0])
	if !reflect.DeepEqual(msg[model.RoleAssistant], []string{"answer"}) {
		t.Errorf("assistant = %v", msg[model.RoleAssistant])
	}
	if len(msg[model.RoleToolOutput]) != 0 || len(ss[0].ToolCalls) != 0 {
		t.Errorf("orphan call emitted messages=%v calls=%v", msg[model.RoleToolOutput], ss[0].ToolCalls)
	}
	if ss[0].Title != "first question" || ss[0].Project != "-" {
		t.Errorf("fallback title/project = %q/%q", ss[0].Title, ss[0].Project)
	}
}

// Without turn.started and with no SQLite metadata the parser still yields a
// session with non-zero times and a fallback title from the first user text.
func TestOfficeAceWithoutTurnStartedOrSQLite(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-no-start")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-2.json",
		officeaceEvent(1, 1790000001000, "", "agent.message", map[string]any{"type": "text", "content": "standalone answer"}),
		officeaceEvent(2, 1790000002000, "", "agent.message", map[string]any{
			"type": "system_info", "content": `{"type":"thinking","text":"unmerged thought"}`,
		}),
	)
	ss, err := ParseOfficeAceShard(shard)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse = %v, %d", err, len(ss))
	}
	if ss[0].Started.IsZero() || ss[0].Updated.IsZero() {
		t.Errorf("zero clock %v/%v", ss[0].Started, ss[0].Updated)
	}
	msg := officeaceMessages(ss[0])
	if len(msg[model.RoleAssistant]) != 2 {
		t.Errorf("assistant messages = %v", msg[model.RoleAssistant])
	}
}

// SQLite metadata is read-only and optional: title, cwd and preferredModel
// come from oc_kv_hash when the sqlite3 CLI and database are present.
func TestOfficeAceSQLiteMetadataAndDiscovery(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-sqlite")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, officeAceThreadFile),
		[]byte(`{"threadId":"thread_registry_officeace_001"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-2.json",
		officeaceEventOfThread("thread_registry_officeace_001",
			officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "synthetic question"})),
		officeaceEventOfThread("thread_registry_officeace_001",
			officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "content": "synthetic answer"})),
	)
	if !IsOfficeAceEventFile(shard) {
		t.Fatal("IsOfficeAceEventFile rejected its own shard")
	}
	if IsOfficeAceEventFile(filepath.Join(dir, officeAceThreadFile)) {
		t.Fatal("IsOfficeAceEventFile accepted thread.json")
	}
	if !IsOfficeAceDB(OfficeAceDB()) {
		t.Fatal("IsOfficeAceDB rejected its own database path")
	}
	if IsOfficeAceEventFile(filepath.Join(home, "elsewhere", "conversation-events", "x", "1-2.json")) {
		t.Fatal("IsOfficeAceEventFile accepted a path outside its root")
	}
	if _, ok := officeAceShardSpan("thread.json"); ok {
		t.Fatal("officeAceShardSpan accepted thread.json")
	}
	if _, ok := officeAceShardSpan("9-1.json"); ok {
		t.Fatal("officeAceShardSpan accepted an inverted span")
	}
	if got := firstTitleLine("  first line\nsecond line "); got != "first line" {
		t.Errorf("firstTitleLine = %q", got)
	}
	if !SQLite3Available() {
		// Still exercise the SQL quoting and clock parsing helpers that the
		// metadata path uses when sqlite3 is unavailable.
		if got := officeAceSQLQuote("a'b"); got != "a''b" {
			t.Errorf("officeAceSQLQuote = %q", got)
		}
		if got := officeAceMillisString("not-a-number"); !got.IsZero() {
			t.Errorf("officeAceMillisString(bad) = %v", got)
		}
		if got := officeAceMillisString("1790000000000"); !got.Equal(time.UnixMilli(1790000000000)) {
			t.Errorf("officeAceMillisString = %v", got)
		}
		t.Skip("sqlite3 not installed")
	}
	if got := officeAceSQLQuote("a'b"); got != "a''b" {
		t.Errorf("officeAceSQLQuote = %q", got)
	}
	sql, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "registry", "officeace", "storage.sqlite.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if seedOut, seedErr := exec.CommandContext(t.Context(), "sqlite3", OfficeAceDB(), string(sql)).CombinedOutput(); seedErr != nil {
		t.Fatalf("seed sqlite: %v %s", seedErr, seedOut)
	}
	ss, err := ParseOfficeAceShard(shard)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse = %v, %d", err, len(ss))
	}
	s := ss[0]
	if s.Title != "Synthetic office fixture" || s.Project != "workspace/officeace-fixture" {
		t.Errorf("title/project = %q/%q", s.Title, s.Project)
	}
	if s.Model == nil || s.Model.ID != "synthetic-office-model" {
		t.Errorf("model = %+v", s.Model)
	}
	if got := s.Started.UTC(); !got.Equal(time.UnixMilli(1790000000000)) {
		t.Errorf("started = %v, want sqlite createdAt", got)
	}
	if got := s.Updated.UTC(); !got.Equal(time.UnixMilli(1790000009000)) {
		t.Errorf("updated = %v, want sqlite lastActiveAt", got)
	}
}

// DEJA_OFFICEACE_ROOT names the data directory itself; OFFICE_CLAW_DATA_DIR
// names the base the app treats as ~/.office-claw, whose store is at
// runtime/data. The default follows the app to ~/.office-claw/runtime/data.
func TestOfficeAceRootSelection(t *testing.T) {
	home := officeaceTestEnv(t)
	base := filepath.Join(home, "runtime-home")
	t.Setenv("OFFICE_CLAW_DATA_DIR", base)
	if got := OfficeAceDataDir(); got != filepath.Join(base, "runtime", "data") {
		t.Errorf("OfficeAceDataDir with OFFICE_CLAW_DATA_DIR = %q", got)
	}
	want := filepath.Join(base, "runtime", "data", officeAceEventsDir)
	if roots := OfficeAceEventRoots(); len(roots) != 1 || roots[0] != want {
		t.Errorf("roots = %v, want [%s]", roots, want)
	}
	t.Setenv("OFFICE_CLAW_DATA_DIR", "")
	data := filepath.Join(home, "portable", "data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	if got := OfficeAceDataDir(); got != data {
		t.Errorf("OfficeAceDataDir with DEJA_OFFICEACE_ROOT = %q, want %q", got, data)
	}
	if roots := OfficeAceEventRoots(); len(roots) != 1 || roots[0] != filepath.Join(data, officeAceEventsDir) {
		t.Errorf("roots with DEJA_OFFICEACE_ROOT = %v", roots)
	}
	t.Setenv("DEJA_OFFICEACE_ROOT", "")
	if got := OfficeAceDataDir(); got != filepath.Join(home, ".office-claw", "runtime", "data") {
		t.Errorf("default data dir = %q", got)
	}
	primary := filepath.Join(home, ".office-claw", "runtime", "data", officeAceEventsDir)
	if got := OfficeAceEventRoots(); len(got) != 1 || got[0] != primary {
		t.Errorf("default roots = %v, want [%s]", got, primary)
	}
}

// The default home layout is discovered without any env override: a shard
// under ~/.office-claw/runtime/data/conversation-events is found, and a store
// left in the older ~/.office-claw/data location stays a secondary candidate.
func TestOfficeAceDefaultHomeDiscovery(t *testing.T) {
	home := officeaceTestEnv(t)
	primaryDir := filepath.Join(home, ".office-claw", "runtime", "data", officeAceEventsDir, "synthetic-primary")
	if err := os.MkdirAll(primaryDir, 0o755); err != nil {
		t.Fatal(err)
	}
	primaryShard := officeaceWriteShard(t, primaryDir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "runtime question"}),
		officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "content": "runtime answer"}),
	)
	if !IsOfficeAceEventFile(primaryShard) {
		t.Fatal("IsOfficeAceEventFile rejected a shard under runtime/data")
	}
	if files := OfficeAceEventFiles(); len(files) != 1 || files[0] != primaryShard {
		t.Fatalf("OfficeAceEventFiles = %v, want [%s]", files, primaryShard)
	}
	if ss := LoadOfficeAce(); len(ss) != 1 || ss[0].ID != "synthetic-primary" {
		t.Fatalf("LoadOfficeAce = %d sessions, want the runtime/data one", len(ss))
	}

	legacyDir := filepath.Join(home, ".office-claw", "data", officeAceEventsDir, "synthetic-legacy")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyShard := officeaceWriteShard(t, legacyDir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "legacy question"}),
		officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "content": "legacy answer"}),
	)
	roots := OfficeAceEventRoots()
	if len(roots) != 2 || roots[0] != filepath.Join(home, ".office-claw", "runtime", "data", officeAceEventsDir) ||
		roots[1] != filepath.Join(home, ".office-claw", "data", officeAceEventsDir) {
		t.Fatalf("roots with legacy store = %v", roots)
	}
	if !IsOfficeAceEventFile(legacyShard) {
		t.Fatal("IsOfficeAceEventFile rejected a shard under the legacy root")
	}
	if files := OfficeAceEventFiles(); len(files) != 2 {
		t.Fatalf("OfficeAceEventFiles = %v, want both roots", files)
	}
}

// Extra home roots keep contributing their runtime/data store, behind the
// primary root and deduplicated.
func TestOfficeAceExtraHomeRootsUnchanged(t *testing.T) {
	home := officeaceTestEnv(t)
	extra := filepath.Join(t.TempDir(), "extra-home")
	extraDir := filepath.Join(extra, ".office-claw", "runtime", "data", officeAceEventsDir, "synthetic-extra")
	if err := os.MkdirAll(extraDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, extraDir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "extra question"}),
		officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "content": "extra answer"}),
	)
	t.Setenv("DEJA_HOME_ROOTS", extra)
	primary := filepath.Join(home, ".office-claw", "runtime", "data", officeAceEventsDir)
	extraRoot := filepath.Join(extra, ".office-claw", "runtime", "data", officeAceEventsDir)
	roots := OfficeAceEventRoots()
	if len(roots) != 2 || roots[0] != primary || roots[1] != extraRoot {
		t.Fatalf("roots = %v, want [%s %s]", roots, primary, extraRoot)
	}
	if !IsOfficeAceEventFile(shard) {
		t.Fatal("IsOfficeAceEventFile rejected a shard under the extra home root")
	}
}

// Each discovered root pairs with the storage.sqlite beside it: a thread under
// the legacy root reads the legacy database, not the primary one. IsOfficeAceDB
// accepts the database beside any discovered root and rejects a foreign one.
func TestOfficeAceMetadataBesideEachRoot(t *testing.T) {
	home := officeaceTestEnv(t)
	legacyData := filepath.Join(home, ".office-claw", "data")
	legacyDir := filepath.Join(legacyData, officeAceEventsDir, "synthetic-legacy-meta")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, officeAceThreadFile),
		[]byte(`{"threadId":"thread_registry_officeace_001"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, legacyDir, "1-2.json",
		officeaceEventOfThread("thread_registry_officeace_001",
			officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "synthetic question"})),
		officeaceEventOfThread("thread_registry_officeace_001",
			officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "content": "synthetic answer"})),
	)
	legacyDB := filepath.Join(legacyData, officeAceDBFile)
	if !IsOfficeAceDB(OfficeAceDB()) {
		t.Fatal("IsOfficeAceDB rejected the primary database path")
	}
	if !IsOfficeAceDB(legacyDB) {
		t.Fatal("IsOfficeAceDB rejected the legacy root's database path")
	}
	if IsOfficeAceDB(filepath.Join(home, "elsewhere", officeAceDBFile)) {
		t.Fatal("IsOfficeAceDB accepted a database outside every discovered root")
	}
	if got := officeAceDBForDir(legacyDir); got != legacyDB {
		t.Fatalf("officeAceDBForDir = %q, want %q", got, legacyDB)
	}
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	sql, err := os.ReadFile(filepath.Join("..", "..", "fixtures", "registry", "officeace", "storage.sqlite.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if seedOut, seedErr := exec.CommandContext(t.Context(), "sqlite3", legacyDB, string(sql)).CombinedOutput(); seedErr != nil {
		t.Fatalf("seed legacy sqlite: %v %s", seedErr, seedOut)
	}
	ss, err := ParseOfficeAceShard(shard)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse = %v, %d sessions", err, len(ss))
	}
	if ss[0].Title != "Synthetic office fixture" {
		t.Errorf("title = %q, want the metadata beside the legacy root", ss[0].Title)
	}
}

// A portable Windows install keeps its store under <install>/data and the app
// records <install> in the registry. The injected hook stands in for that
// registry read (hermetic on any OS): the install root becomes a candidate
// behind the primary root, its shards and storage.sqlite are discovered, and
// the session loads. A missing store, an empty answer, or an explicit env
// override leaves the roots alone.
func TestOfficeAcePortableInstallDiscovery(t *testing.T) {
	home := officeaceTestEnv(t)
	installDir := filepath.Join(t.TempDir(), "PortableOfficeAce")
	data := filepath.Join(installDir, "data")
	installRoot := filepath.Join(data, officeAceEventsDir)
	dir := filepath.Join(installRoot, "synthetic-install")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, officeAceThreadFile),
		[]byte(`{"threadId":"thread_officeace_install_synthetic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-2.json",
		officeaceEventOfThread("thread_officeace_install_synthetic",
			officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "install question"})),
		officeaceEventOfThread("thread_officeace_install_synthetic",
			officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "content": "install answer"})),
	)

	// Without an install answer (as off Windows) nothing changes.
	primary := filepath.Join(home, ".office-claw", "runtime", "data", officeAceEventsDir)
	if roots := OfficeAceEventRoots(); len(roots) != 1 || roots[0] != primary {
		t.Fatalf("roots without install answer = %v, want [%s]", roots, primary)
	}

	// The real validation helper accepts the install root with a store beside it
	// and rejects a blank path or an install with no conversation-events store.
	if got := officeAceInstallDataDir(installDir); got != data {
		t.Fatalf("officeAceInstallDataDir(%q) = %q, want %q", installDir, got, data)
	}
	if got := officeAceInstallDataDir("   "); got != "" {
		t.Errorf("officeAceInstallDataDir(blank) = %q, want empty", got)
	}
	if got := officeAceInstallDataDir(filepath.Join(t.TempDir(), "no-store")); got != "" {
		t.Errorf("officeAceInstallDataDir(missing store) = %q, want empty", got)
	}

	prevInstallDir := officeAceInstallDir
	officeAceInstallDir = func() string { return officeAceInstallDataDir(installDir) }
	t.Cleanup(func() { officeAceInstallDir = prevInstallDir })

	roots := OfficeAceEventRoots()
	if len(roots) != 2 || roots[0] != primary || roots[1] != installRoot {
		t.Fatalf("roots with install = %v, want [%s %s]", roots, primary, installRoot)
	}
	if !IsOfficeAceEventFile(shard) {
		t.Fatal("IsOfficeAceEventFile rejected a shard under the install root")
	}
	if got := len(OfficeAceEventFiles()); got != 1 {
		t.Fatalf("OfficeAceEventFiles = %d files, want 1", got)
	}
	installDB := filepath.Join(data, officeAceDBFile)
	if !IsOfficeAceDB(installDB) {
		t.Fatal("IsOfficeAceDB rejected the database beside the install root")
	}
	foundDB := false
	for _, db := range OfficeAceDBs() {
		if db == installDB {
			foundDB = true
		}
	}
	if !foundDB {
		t.Fatalf("OfficeAceDBs = %v, want it to include %s", OfficeAceDBs(), installDB)
	}
	loaded := LoadOfficeAce()
	if len(loaded) != 1 || loaded[0].ID != "synthetic-install" {
		t.Fatalf("LoadOfficeAce = %d sessions, want the install one", len(loaded))
	}
	if got := len(loaded[0].Messages); got != 2 {
		t.Errorf("install session messages = %d, want 2", got)
	}

	// An install pointing back at the primary data directory is deduplicated.
	officeAceInstallDir = func() string { return filepath.Join(home, ".office-claw", "runtime", "data") }
	if roots := OfficeAceEventRoots(); len(roots) != 1 || roots[0] != primary {
		t.Errorf("roots with duplicate install root = %v, want [%s]", roots, primary)
	}

	// An explicit env override is still the whole answer: the install root is
	// skipped, exactly like the legacy and extra-home candidates.
	override := filepath.Join(t.TempDir(), "override-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", override)
	officeAceInstallDir = func() string { return data }
	wantOverride := filepath.Join(override, officeAceEventsDir)
	if roots := OfficeAceEventRoots(); len(roots) != 1 || roots[0] != wantOverride {
		t.Errorf("roots with env override = %v, want [%s]", roots, wantOverride)
	}
}

// Only <root>/<thread>/<lo>-<hi>.json is an event shard. A shard-named file
// directly under the events root, or one nested deeper under a thread
// directory, is neither discovered nor claimed by the registry's Match
// predicate: every reader folds a shard into its parent directory, so a loose
// match hands the wrong directory to the parser.
func TestOfficeAceEventFilesStrictThreadShape(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	root := filepath.Join(data, officeAceEventsDir)
	threadDir := filepath.Join(root, "synthetic-thread")
	nested := filepath.Join(threadDir, "nested")
	deeper := filepath.Join(root, "a", "b")
	for _, dir := range []string{threadDir, nested, deeper} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	good := officeaceWriteShard(t, threadDir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "strict shape"}),
	)
	rootShard := officeaceWriteShard(t, root, "1-2.json")
	nestedShard := officeaceWriteShard(t, nested, "3-4.json")
	deeperShard := officeaceWriteShard(t, deeper, "5-6.json")
	if err := os.WriteFile(filepath.Join(threadDir, "notes.json"), []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(threadDir, officeAceThreadFile), []byte(`{"threadId":"thread_strict"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	files := OfficeAceEventFiles()
	if len(files) != 1 || files[0] != good {
		t.Fatalf("OfficeAceEventFiles = %v, want only %s", files, good)
	}
	if !IsOfficeAceEventFile(good) {
		t.Error("IsOfficeAceEventFile rejected a shard at <root>/<thread>/<lo>-<hi>.json")
	}
	for _, p := range []string{
		rootShard,
		nestedShard,
		deeperShard,
		filepath.Join(threadDir, "notes.json"),
		filepath.Join(threadDir, officeAceThreadFile),
	} {
		if IsOfficeAceEventFile(p) {
			t.Errorf("IsOfficeAceEventFile accepted %s, want false", p)
		}
	}
}

// A failed tool_result marks the paired call as failed (status error/failed/
// cancelled/refused/denied), and a result with no tool_use produces neither
// output nor an error count.
func TestOfficeAceFailedToolResultAndOrphanResult(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-failed-tool")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-8.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "run the check"}),
		officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "tool_use", "toolCallId": "call-fail", "toolName": "bash"}),
		officeaceEvent(3, 1790000003000, "turn-1", "agent.message", map[string]any{"type": "tool_result", "toolCallId": "call-fail", "content": "exit status 1", "status": "error"}),
		officeaceEvent(4, 1790000004000, "turn-1", "agent.message", map[string]any{"type": "tool_use", "toolCallId": "call-ok", "toolName": "grep"}),
		officeaceEvent(5, 1790000005000, "turn-1", "agent.message", map[string]any{"type": "tool_result", "toolCallId": "call-ok", "content": "match", "status": "completed"}),
		officeaceEvent(6, 1790000006000, "turn-1", "agent.message", map[string]any{"type": "tool_use", "toolCallId": "call-orphan", "toolName": "read"}),
		officeaceEvent(7, 1790000007000, "turn-1", "agent.message", map[string]any{"type": "tool_result", "toolCallId": "call-orphan-result", "content": "no call beside this", "status": "failed"}),
	)
	ss, err := ParseOfficeAceShard(shard)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse = %v, %d sessions", err, len(ss))
	}
	s := ss[0]
	if s.ToolCalls["bash"] != 1 || s.ToolCalls["grep"] != 1 {
		t.Errorf("tool calls = %v, want bash=1 grep=1", s.ToolCalls)
	}
	if len(s.ToolCalls) != 2 {
		t.Errorf("tool calls = %v, want the orphan result counted nowhere", s.ToolCalls)
	}
	if s.ToolErrors != 1 {
		t.Errorf("ToolErrors = %d, want 1 (the status=error result only)", s.ToolErrors)
	}
	msg := officeaceMessages(s)
	if want := []string{"exit status 1", "match"}; !reflect.DeepEqual(msg[model.RoleToolOutput], want) {
		t.Errorf("tool output = %v, want %v", msg[model.RoleToolOutput], want)
	}
}

// lastTime is the newest event timestamp in the turn, not the timestamp of
// whichever event happens to come last in seq order: a shard written with an
// older tail timestamp must not pull the assistant message time back.
func TestOfficeAceLastTimeIsMaxTimestamp(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-ooo-ts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-3.json",
		officeaceEvent(1, 1790000003000, "turn-1", "turn.started", map[string]any{"content": "out of order clock"}),
		officeaceEvent(2, 1790000005000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "answer"}),
		officeaceEvent(3, 1790000002000, "turn-1", "turn.finished", map[string]any{"status": "completed"}),
	)
	ss, err := ParseOfficeAceShard(shard)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse = %v, %d sessions", err, len(ss))
	}
	want := time.UnixMilli(1790000005000)
	var assistant model.Message
	for _, m := range ss[0].Messages {
		if m.Role == model.RoleAssistant {
			assistant = m
		}
	}
	if !assistant.Time.Equal(want) {
		t.Errorf("assistant message time = %v, want the max timestamp %v", assistant.Time, want)
	}
	if ss[0].Updated.Before(want) {
		t.Errorf("session Updated = %v, want at least %v", ss[0].Updated, want)
	}
}

// Dedup is by seq and by eventId independently: either non-empty value seen
// before skips the event, a seq 0 event is still deduped by its non-empty
// eventId, and events with neither identity are kept.
func TestOfficeAceDedupesBySeqOrEventIDIndependently(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-dedup")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	withID := func(ev officeAceEnvelope, id string) officeAceEnvelope {
		ev.EventID = id
		return ev
	}
	noSeq := func(ev officeAceEnvelope) officeAceEnvelope {
		ev.Seq = 0
		return ev
	}
	officeaceWriteShard(t, dir, "1-5.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "dedup question"}),
		// same seq, different eventId in the overlap: still the same event
		withID(officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "A"}), "evt-a"),
		// same eventId, later seq: still the same event
		withID(officeaceEvent(3, 1790000003000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "B"}), "evt-b"),
	)
	officeaceWriteShard(t, dir, "2-6.json",
		withID(officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "A"}), "evt-a-retry"),
		withID(officeaceEvent(4, 1790000004000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "B"}), "evt-b"),
		// seq 0, no eventId: nothing to dedupe by, so it counts
		noSeq(withID(officeaceEvent(5, 1790000005000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "C"}), "")),
		// seq 0 repeated with a non-empty eventId: deduped by eventId
		noSeq(withID(officeaceEvent(6, 1790000006000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "D"}), "evt-d")),
		noSeq(withID(officeaceEvent(6, 1790000006000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "D"}), "evt-d")),
	)
	ss, err := ParseOfficeAceShard(filepath.Join(dir, "1-5.json"))
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse = %v, %d sessions", err, len(ss))
	}
	msg := officeaceMessages(ss[0])
	if want := []string{"CDAB"}; !reflect.DeepEqual(msg[model.RoleAssistant], want) {
		t.Errorf("assistant = %v, want %v (each event folded once)", msg[model.RoleAssistant], want)
	}
}

// officeAceExpandPercent is a single non-recursive pass: unknown variables and
// unclosed markers stay verbatim, a known variable expands once, and a value
// naming itself (or two naming each other) terminates instead of looping.
func TestOfficeAceExpandPercentSinglePass(t *testing.T) {
	t.Setenv("DEJA_OA_TEST_DIR", `C:\Program Files\OfficeAce`)
	t.Setenv("DEJA_OA_TEST_SIBLING", "sib")
	t.Setenv("DEJA_OA_TEST_SELF", "%DEJA_OA_TEST_SELF%")
	t.Setenv("DEJA_OA_TEST_A", "%DEJA_OA_TEST_B%")
	t.Setenv("DEJA_OA_TEST_B", "%DEJA_OA_TEST_A%")
	cases := []struct {
		in, want string
	}{
		{`%DEJA_OA_TEST_DIR%\data`, `C:\Program Files\OfficeAce\data`},
		{`%DEJA_OA_TEST_DIR%%DEJA_OA_TEST_SIBLING%`, `C:\Program Files\OfficeAcesib`},
		{`%DEJA_OA_TEST_MISSING_VAR%\data`, `%DEJA_OA_TEST_MISSING_VAR%\data`},
		{`C:\dir\%DEJA_OA_TEST_DIR`, `C:\dir\%DEJA_OA_TEST_DIR`},
		{`%%`, `%%`},
		{`%DEJA_OA_TEST_SELF%`, `%DEJA_OA_TEST_SELF%`},
		{`%DEJA_OA_TEST_A%`, `%DEJA_OA_TEST_B%`},
		{`plain`, `plain`},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, tc := range cases {
			if got := officeAceExpandPercent(tc.in); got != tc.want {
				t.Errorf("officeAceExpandPercent(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("officeAceExpandPercent did not terminate (self-referential or cyclic value)")
	}
}

// The envelope fields are validated, not merely decoded: an element naming
// another document type, another protocol version or another thread is skipped
// and counted in the ingest diagnostics, while this thread's own events still
// parse. Nothing about a stray element fails the shard or the thread.
func TestOfficeAceSkipsForeignEnvelopeEventsAndCounts(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-envelope")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, officeAceThreadFile),
		[]byte(`{"threadId":"thread_officeace_synthetic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	unknownType := officeaceEvent(5, 1790000005000, "turn-2", "agent.message", map[string]any{
		"type": "text", "origin": "stream", "content": "unknown envelope type text",
	})
	unknownType.Type = "conversation.digest"
	foreign := officeaceEventOfThread("thread_other",
		officeaceEvent(6, 1790000006000, "turn-3", "agent.message", map[string]any{
			"type": "text", "origin": "stream", "content": "foreign thread text",
		}))
	future := officeaceEvent(7, 1790000007000, "turn-4", "agent.message", map[string]any{
		"type": "text", "origin": "stream", "content": "future protocol text",
	})
	future.ProtocolVersion = 2
	shard := officeaceWriteShard(t, dir, "1-7.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "good question"}),
		officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "origin": "stream", "content": "good answer"}),
		unknownType, foreign, future,
	)
	ss, err := ParseOfficeAceShard(shard)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse = %v, %d sessions", err, len(ss))
	}
	msg := officeaceMessages(ss[0])
	if want := []string{"good answer"}; !reflect.DeepEqual(msg[model.RoleAssistant], want) {
		t.Fatalf("assistant = %v, want %v (foreign envelopes must not fold into this thread)", msg[model.RoleAssistant], want)
	}
	if got := DiagMalformedCounts()[shard]; got != 3 {
		t.Errorf("DiagMalformedCounts[%s] = %d, want 3 skipped events", shard, got)
	}
	if got := len(DiagUnusableRecords()[shard]); got != 3 {
		t.Errorf("DiagUnusableRecords[%s] has %d entries, want 3", shard, got)
	}
	if DiagReasons()[shard] == "" {
		t.Error("DiagReasons has no reason for the skipped events")
	}
}

// An envelope with no threadId or protocolVersion has nothing to contradict
// and is accepted, so a partial shard without the envelope fields still parses.
func TestOfficeAceAcceptsEnvelopeWithoutThreadID(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-no-envelope")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, officeAceThreadFile),
		[]byte(`{"threadId":"thread_officeace_synthetic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bare := officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "content": "bare answer"})
	bare.ThreadID = ""
	bare.ProtocolVersion = 0
	shard := officeaceWriteShard(t, dir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "bare question"}),
		bare,
	)
	ss, err := ParseOfficeAceShard(shard)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse = %v, %d sessions", err, len(ss))
	}
	if want := []string{"bare answer"}; !reflect.DeepEqual(officeaceMessages(ss[0])[model.RoleAssistant], want) {
		t.Errorf("assistant = %v, want %v", officeaceMessages(ss[0])[model.RoleAssistant], want)
	}
	if got := DiagMalformedCounts()[shard]; got != 0 {
		t.Errorf("DiagMalformedCounts[%s] = %d, want 0", shard, got)
	}
}

// Two roots naming one directory — an extra home that is a symlink to the real
// one — are one root: the thread is discovered and loaded once, and the
// symlinked spelling of a shard still names the thread under the root.
func TestOfficeAceAliasedRootsDedupeToStore(t *testing.T) {
	home := officeaceTestEnv(t)
	primaryRoot := filepath.Join(home, ".office-claw", "runtime", "data", officeAceEventsDir)
	dir := filepath.Join(primaryRoot, "synthetic-alias")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "alias question"}),
		officeaceEvent(2, 1790000002000, "turn-1", "agent.message", map[string]any{"type": "text", "content": "alias answer"}),
	)
	alias := filepath.Join(t.TempDir(), "home-alias")
	if err := os.Symlink(home, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	t.Setenv("DEJA_HOME_ROOTS", alias)
	if roots := OfficeAceEventRoots(); len(roots) != 1 || roots[0] != primaryRoot {
		t.Fatalf("OfficeAceEventRoots = %v, want only %s", roots, primaryRoot)
	}
	if files := OfficeAceEventFiles(); len(files) != 1 || files[0] != shard {
		t.Fatalf("OfficeAceEventFiles = %v, want only %s", files, shard)
	}
	if loaded := LoadOfficeAce(); len(loaded) != 1 {
		t.Fatalf("LoadOfficeAce = %d sessions, want 1 (an aliased root must not load the thread twice)", len(loaded))
	}
	if stores := OfficeAceStoreDirs(); len(stores) != 1 {
		t.Fatalf("OfficeAceStoreDirs = %v, want one store directory", stores)
	}
	aliasShard := filepath.Join(alias, ".office-claw", "runtime", "data", officeAceEventsDir, "synthetic-alias", "1-2.json")
	if got := officeAceThreadDirUnder(primaryRoot, aliasShard); got == "" {
		t.Errorf("officeAceThreadDirUnder rejected the symlinked spelling of %s", aliasShard)
	}
}

// officeAceRootKey folds case and slashes on Windows only: C:\X and c:\x are
// one directory there, while POSIX case stays significant.
func TestOfficeAceRootKeyFoldsCaseOnWindowsOnly(t *testing.T) {
	win := officeAceRootKeyFor("windows", `C:\Users\X\.office-claw\runtime\data\conversation-events`)
	other := officeAceRootKeyFor("windows", `c:\users\x\.office-claw\RUNTIME\data\conversation-events`)
	if win != other {
		t.Errorf("windows keys differ for one directory: %q vs %q", win, other)
	}
	posix := officeAceRootKeyFor("linux", "/Store/conversation-events")
	posixOther := officeAceRootKeyFor("linux", "/store/conversation-events")
	if posix == posixOther {
		t.Errorf("posix keys folded case: %q == %q", posix, posixOther)
	}
}

// The store's own bookkeeping beside the event shards is listed as sidecar
// files, so doctor places it instead of counting it as unread transcripts.
func TestOfficeAceSidecarFilesPlaceStoreBookkeeping(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-sidecar")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(data, "redis-cutover"), 0o755); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "sidecar question"}),
	)
	threadFile := filepath.Join(dir, officeAceThreadFile)
	if err := os.WriteFile(threadFile, []byte(`{"threadId":"thread_officeace_synthetic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(data, "redis-cutover", "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"phase":"done"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(data, officeAceDBFile)
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range OfficeAceSidecarFiles() {
		got[filepath.Clean(p)] = true
	}
	for _, want := range []string{threadFile, manifest, db} {
		if !got[filepath.Clean(want)] {
			t.Errorf("OfficeAceSidecarFiles missing %s", want)
		}
	}
	if got[filepath.Clean(shard)] {
		t.Errorf("OfficeAceSidecarFiles listed the event shard %s", shard)
	}
}

// The sidecar list names the store's own bookkeeping and stops there. An
// unknown .json inside a thread directory, a pseudo-shard below the thread
// level, and a cutover file deja has not seen are not bookkeeping deja knows:
// they stay out of the list, so doctor still counts them as not recognised.
func TestOfficeAceSidecarFilesExcludeUnknownFiles(t *testing.T) {
	home := officeaceTestEnv(t)
	data := filepath.Join(home, "officeace-data")
	t.Setenv("DEJA_OFFICEACE_ROOT", data)
	dir := filepath.Join(data, officeAceEventsDir, "synthetic-strict")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "strict question"}),
	)
	threadFile := filepath.Join(dir, officeAceThreadFile)
	if err := os.WriteFile(threadFile, []byte(`{"threadId":"thread_officeace_strict"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(dir, "stray.json")
	if err := os.WriteFile(stray, []byte(`{"note":"unknown file in a thread dir"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(dir, "scratch")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	pseudo := filepath.Join(nested, "1-2.json")
	if err := os.WriteFile(pseudo, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	cutover := filepath.Join(data, "redis-cutover")
	if err := os.MkdirAll(cutover, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(cutover, "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"phase":"done"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mystery := filepath.Join(cutover, "mystery.json")
	if err := os.WriteFile(mystery, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(data, officeAceDBFile)
	if err := os.WriteFile(db, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range OfficeAceSidecarFiles() {
		got[filepath.Clean(p)] = true
	}
	for _, want := range []string{threadFile, manifest, db} {
		if !got[filepath.Clean(want)] {
			t.Errorf("OfficeAceSidecarFiles missing known bookkeeping %s", want)
		}
	}
	for _, notWant := range []string{shard, stray, pseudo, mystery} {
		if got[filepath.Clean(notWant)] {
			t.Errorf("OfficeAceSidecarFiles listed unknown file %s", notWant)
		}
	}
}

// The portable-install probe is memoised for the process: OfficeAceEventRoots
// runs for every file the registry matches, and uncached each run reads the
// registry once more.
func TestOfficeAceInstallDirProbedOnceForManyFiles(t *testing.T) {
	officeaceTestEnv(t)
	installData := filepath.Join(t.TempDir(), "PortableOfficeAce", "data")
	dir := filepath.Join(installData, officeAceEventsDir, "synthetic-probe")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	shard := officeaceWriteShard(t, dir, "1-2.json",
		officeaceEvent(1, 1790000001000, "turn-1", "turn.started", map[string]any{"content": "probe question"}),
	)
	prevProbe := officeAceInstallDirProbe
	prevDir := officeAceInstallDir
	t.Cleanup(func() {
		officeAceInstallDirProbe = prevProbe
		officeAceInstallDir = prevDir
	})
	calls := 0
	officeAceInstallDirProbe = func() string {
		calls++
		return installData
	}
	ResetOfficeAceInstallDirCacheForTest()
	wantRoot := filepath.Join(installData, officeAceEventsDir)
	for range 3 {
		found := false
		for _, r := range OfficeAceEventRoots() {
			if r == wantRoot {
				found = true
			}
		}
		if !found {
			t.Fatalf("OfficeAceEventRoots did not include the injected install root %s", wantRoot)
		}
	}
	for range 3 {
		if !IsOfficeAceEventFile(shard) {
			t.Fatalf("IsOfficeAceEventFile rejected %s", shard)
		}
	}
	if calls != 1 {
		t.Fatalf("install probe called %d times, want 1 (memoised for the process)", calls)
	}
}
