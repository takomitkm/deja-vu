package sources

// Synthetic Today CN (Today desktop) stores for the reader's tests. The
// encoders reuse the LevelDB / snappy / IndexedDB key / V8 structured-clone
// helpers in doubao_test.go, so the tests exercise the full decoder stack
// end to end. The committed conformance fixture in fixtures/registry/today/
// is produced by TestTodayWriteFixture with DEJA_WRITE_TODAY_FIXTURE_DIR
// pointing at the repository root; ordinary runs skip it.
//
// Every string here is invented; no real conversation text is included.

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

const (
	todayFixtureConv1 = "conv-alpha-0001"
	todayFixtureConv2 = "conv-beta-0002"
	todayFixtureEmpty = "conv-empty-0003"
)

// todayPart builds one body.parts element.
func todayPart(messageType string, content []vkv) []byte {
	return vobj(
		vk("messageType", encodeV8String(messageType)),
		vk("content", vobj(content...)),
	)
}

// todayToolCall builds one entry of turn.content.toolCalls.
func todayToolCall(id, name, status string) []byte {
	return vobj(
		vk("toolCallId", encodeV8String(id)),
		vk("toolName", encodeV8String(name)),
		vk("status", encodeV8String(status)),
	)
}

// todayMessageValue builds one canonicalMessages value. order, created and
// updated are millisecond timestamps; isFinal follows the real schema.
func todayMessageValue(msgID, convID, role, cursor string, order, created, updated int64, isFinal bool, parts ...[]byte) []byte {
	return todayMessageOrdered(msgID, convID, role, cursor, encodeV8Double(float64(order)), created, updated, isFinal, parts...)
}

// todayMessageOrdered is todayMessageValue with the raw V8 segmentOrder value.
// A nil orderV8 omits segmentOrder from the record.
func todayMessageOrdered(msgID, convID, role, cursor string, orderV8 []byte, created, updated int64, isFinal bool, parts ...[]byte) []byte {
	pairs := []vkv{
		vk("id", encodeV8String(msgID)),
		vk("conversationId", encodeV8String(convID)),
		vk("threadId", encodeV8String("thread-1")),
		vk("cursor", encodeV8String(cursor)),
		vk("role", encodeV8String(role)),
		vk("state", encodeV8String("completed")),
		vk("isFinal", boolV8(isFinal)),
		vk("createdAt", encodeV8Double(float64(created))),
		vk("updatedAt", encodeV8Double(float64(updated))),
		vk("body", vobj(vk("parts", encodeV8Dense(parts)))),
		vk("scopeKey", encodeV8String("scope-1")),
		vk("segmentId", encodeV8String("seg-1")),
	}
	if orderV8 != nil {
		pairs = append(pairs, vk("segmentOrder", orderV8))
	}
	pairs = append(pairs,
		vk("appliedEpoch", encodeV8Int32(1)),
		vk("cacheAdmission", encodeV8String("full")),
	)
	return vobj(pairs...)
}

func boolV8(b bool) []byte {
	if b {
		return []byte{0x54}
	}
	return []byte{0x46}
}

// todaySegmentValue builds one messageSegments value with a hasMoreOlder flag.
func todaySegmentValue(convID, segID string, hasMoreOlder bool) []byte {
	return vobj(
		vk("scopeKey", encodeV8String("scope-1")),
		vk("conversationId", encodeV8String(convID)),
		vk("id", encodeV8String(segID)),
		vk("oldestOrder", encodeV8Double(1)),
		vk("newestOrder", encodeV8Double(9)),
		vk("hasMoreOlder", boolV8(hasMoreOlder)),
		vk("hasMoreNewer", boolV8(false)),
		vk("updatedAt", encodeV8Double(1792575407000)),
	)
}

func todayStateValue(convID string) []byte {
	return vobj(
		vk("scopeKey", encodeV8String("scope-1")),
		vk("conversationId", encodeV8String(convID)),
		vk("activeSegmentId", encodeV8String("seg-1")),
		vk("tailSegmentId", encodeV8String("seg-1")),
		vk("initialized", boolV8(true)),
		vk("updatedAt", encodeV8Double(1792575407000)),
	)
}

func todayTextPart(s string) []byte {
	return todayPart("text", []vkv{vk("text", encodeV8String(s))})
}

func todayTurnPart(text []string, tools ...[]byte) []byte {
	content := []vkv{vk("text", encodeV8Dense(stringValues(text)))}
	if len(tools) > 0 {
		content = append(content, vk("toolCalls", encodeV8Dense(tools)))
	}
	return todayPart("turn", content)
}

func stringValues(items []string) [][]byte {
	out := make([][]byte, 0, len(items))
	for _, s := range items {
		out = append(out, encodeV8String(s))
	}
	return out
}

// todayStore assembles a minimal Today IndexedDB LevelDB directory. The
// object-store ids intentionally differ from the real store's 6/1 so the tests
// prove recognition by value shape rather than by store number.
func todayStore(t *testing.T, entries []sstEntry, batches [][]byte, compress bool) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Today CN", "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb")
	writeDoubaoStore(t, dir, entries, batches, compress)
	return filepath.Dir(filepath.Dir(filepath.Dir(dir)))
}

func todayFile(root string) string {
	return filepath.Join(root, "Today CN", "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb", "000001.ldb")
}

// todayBaseEntries returns a synthetic store with two ordered conversations,
// all nine part types, tool calls, a segment gap and an empty conversation.
func todayBaseEntries() []sstEntry {
	// Out-of-order keys prove segmentOrder sorting, not LevelDB key order.
	user1 := todayMessageValue("m-u1", todayFixtureConv1, "user", "c-u1", 2,
		1792575407000, 1792575407000, true,
		todayTextPart("synthetic user question"))
	turn1 := todayMessageValue("m-a1", todayFixtureConv1, "assistant", "c-a1", 4,
		1792575409000, 1792575410000, true,
		todayTurnPart([]string{"synthetic turn text"},
			todayToolCall("tc-1", "WebSearch", "completed"),
			todayToolCall("tc-2", "WebFetch", "error")),
		todayPart("text", []vkv{vk("text", encodeV8String("synthetic reply"))}),
		todayPart("file", []vkv{
			vk("filename", encodeV8String("notes.txt")),
			vk("title", encodeV8String("Synthetic notes")),
			vk("mimeType", encodeV8String("text/plain")),
		}),
		todayPart("linkPreview", []vkv{
			vk("title", encodeV8String("Example page")),
			vk("url", encodeV8String("https://example.invalid/page")),
		}),
		todayPart("system_event", []vkv{
			vk("eventType", encodeV8String("turn.completed")),
			vk("data", vobj(vk("text", encodeV8String("synthetic system event")))),
		}),
		todayPart("tail_bubble", []vkv{vk("title", encodeV8String("Synthetic tail"))}),
		todayPart("idea_recommendation_card", []vkv{vk("cardId", encodeV8String("card-1"))}),
		todayPart("message_actions", []vkv{vk("version", encodeV8Int32(1))}),
		todayPart("reaction", []vkv{vk("reactionKey", encodeV8String("thumbs_up"))}),
	)
	user2 := todayMessageValue("m-u2", todayFixtureConv1, "user", "c-u2", 6,
		1792575420000, 1792575420000, true,
		todayTextPart("synthetic follow-up"))
	other := todayMessageValue("m-b1", todayFixtureConv2, "assistant", "c-b1", 1,
		1792575450000, 1792575450000, true,
		todayTextPart("synthetic other conversation"))
	// Empty conversation: metadata only, no canonicalMessages with text.
	emptyState := todayStateValue(todayFixtureEmpty)
	segmentOlder := todaySegmentValue(todayFixtureConv1, "seg-1", true)
	segmentFresh := todaySegmentValue(todayFixtureConv2, "seg-2", false)
	// Non-message record with a cache-shaped body must not be read as a turn.
	cache := vobj(vk("buster", encodeV8String("synthetic")), vk("timestamp", encodeV8Double(1792575407000)))
	encode := encodeSSV
	return []sstEntry{
		{userKey: idbTestStringKey("m-a1"), seq: 10, value: encode(turn1)},
		{userKey: idbTestStringKey("m-u2"), seq: 11, value: encode(user2)},
		{userKey: idbTestStringKey("m-u1"), seq: 12, value: encode(user1)},
		{userKey: idbTestStringKey("m-b1"), seq: 13, value: encode(other)},
		{userKey: idbTestStringKey("empty-state"), seq: 14, value: encode(emptyState)},
		{userKey: idbTestStringKey("seg-older"), seq: 15, value: encode(segmentOlder)},
		{userKey: idbTestStringKey("seg-fresh"), seq: 16, value: encode(segmentFresh)},
		{userKey: idbTestStringKey("TODAY_QUERY_CACHE"), seq: 17, value: encode(cache)},
	}
}

func TestTodayParseAllPartsAndOrdering(t *testing.T) {
	root := todayStore(t, todayBaseEntries(), nil, false)
	t.Setenv("DEJA_TODAY_ROOT", filepath.Join(root, todayAppDir))
	file := todayFile(root)

	files := TodayFiles()
	if len(files) != 1 || files[0] != file {
		t.Fatalf("TodayFiles() = %v, want [%s]", files, file)
	}
	if !IsTodayLevelDbFile(file) {
		t.Fatal("IsTodayLevelDbFile(file) = false")
	}
	bad := filepath.Join(root, "Today CN", "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb", "CURRENT")
	if IsTodayLevelDbFile(bad) {
		t.Fatal("IsTodayLevelDbFile accepted a non-LevelDB file")
	}
	otherDB := filepath.Join(root, "Today CN", "IndexedDB", "http_other.localhost_0.indexeddb.leveldb", "000001.ldb")
	if IsTodayLevelDbFile(otherDB) {
		t.Fatal("IsTodayLevelDbFile accepted a different origin")
	}
	// A sibling root with a shared prefix (the CodeArts-style hardening: a
	// match must never be a prefix match) is not Today's store.
	sibling := filepath.Join(root+"-alt", "Today CN", "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb", "000001.ldb")
	if IsTodayLevelDbFile(sibling) {
		t.Fatal("IsTodayLevelDbFile accepted a sibling root")
	}

	ss, err := ParseTodayFile(file)
	if err != nil {
		t.Fatalf("ParseTodayFile: %v", err)
	}
	if len(ss) != 2 {
		t.Fatalf("got %d sessions, want 2: %+v", len(ss), ss)
	}
	// Sorted by Updated descending.
	if ss[0].ID != todayFixtureConv2 || ss[1].ID != todayFixtureConv1 {
		t.Fatalf("session order = [%s, %s]", ss[0].ID, ss[1].ID)
	}
	for _, s := range ss {
		if s.Harness != "today" || s.Project != "Today CN" || s.Path != filepath.Dir(file) {
			t.Fatalf("unexpected session metadata: %+v", s)
		}
	}
	alpha := ss[1]
	if len(alpha.Messages) != 3 {
		t.Fatalf("alpha messages = %d, want 3", len(alpha.Messages))
	}
	if alpha.Messages[0].Role != "user" || alpha.Messages[0].Text != "synthetic user question" {
		t.Fatalf("first message = %+v", alpha.Messages[0])
	}
	if alpha.Messages[1].Role != "assistant" || alpha.Messages[1].Time.Before(alpha.Messages[0].Time) {
		t.Fatalf("second message = %+v", alpha.Messages[1])
	}
	if alpha.Messages[2].Text != "synthetic follow-up" {
		t.Fatalf("third message = %+v", alpha.Messages[2])
	}
	if alpha.Title != "synthetic user question" {
		t.Fatalf("Title = %q, want the opening user turn", alpha.Title)
	}
	if alpha.ToolCalls["WebSearch"] != 1 || alpha.ToolCalls["WebFetch"] != 1 || alpha.ToolErrors != 1 {
		t.Fatalf("tool calls = %v, errors = %d", alpha.ToolCalls, alpha.ToolErrors)
	}
	msg := alpha.Messages[1].Text
	for _, want := range []string{
		"synthetic turn text", "synthetic reply", "notes.txt", "Synthetic notes",
		"Example page", "https://example.invalid/page", "synthetic system event", "Synthetic tail",
	} {
		if !todayContains(msg, want) {
			t.Errorf("assistant text missing %q: %q", want, msg)
		}
	}
	for _, unwanted := range []string{"card-1", "thumbs_up", "version"} {
		if todayContains(msg, unwanted) {
			t.Errorf("assistant text contains decorative part %q", unwanted)
		}
	}
}

func todayContains(haystack, needle string) bool { return strings.Contains(haystack, needle) }

func TestTodayLoadAndStatsAndIncremental(t *testing.T) {
	root := todayStore(t, todayBaseEntries(), nil, true)
	t.Setenv("DEJA_TODAY_ROOT", filepath.Join(root, todayAppDir))
	ss := LoadToday()
	if len(ss) != 2 {
		t.Fatalf("LoadToday() = %d sessions, want 2", len(ss))
	}
	stats := todayStats{partTypes: map[string]int{}, toolCalls: map[string]int{}}
	records, undecodable, raw := readIndexedDb(filepath.Dir(todayFile(root)))
	if undecodable != 0 || raw != len(todayBaseEntries()) {
		t.Fatalf("readIndexedDb: undecodable=%d raw=%d", undecodable, raw)
	}
	_ = todaySessions(records, filepath.Dir(todayFile(root)), &stats)
	if stats.olderSegments != 1 || stats.olderConversations != 1 {
		t.Fatalf("older gap stats = %+v", stats)
	}
	if stats.emptyConversations != 1 {
		t.Fatalf("emptyConversations = %d, want 1", stats.emptyConversations)
	}
	if stats.malformedRecords != 0 || stats.unknownPartTypes != 0 || stats.duplicateOrders != 0 {
		t.Fatalf("unexpected anomalies: %+v", stats)
	}
	if len(stats.partTypes) != 9 {
		t.Fatalf("partTypes = %v, want all 9 kinds", stats.partTypes)
	}
	since, err := ParseTodayFileSince(todayFile(root), time.UnixMilli(1792575430000))
	if err != nil || len(since) != 1 || since[0].ID != todayFixtureConv2 {
		t.Fatalf("ParseTodayFileSince = %d sessions, err=%v; want only conv2", len(since), err)
	}
}

func TestTodayMalformedAndVersionHistory(t *testing.T) {
	// A canonical message with a malformed body part, an unknown part type,
	// an isFinal=false shell with no text, and a duplicate leveldb version.
	good := todayMessageValue("m-1", "conv-1", "user", "c1", 1, 1792575407000, 1792575407000, true,
		todayTextPart("synthetic question"))
	shell := todayMessageValue("m-2", "conv-1", "assistant", "c2", 2, 1792575408000, 1792575408000, false,
		todayPart("unknown_future_type", []vkv{vk("text", encodeV8String("ignored"))}))
	broken := vobj(
		vk("id", encodeV8String("m-3")),
		vk("conversationId", encodeV8String("conv-1")),
		vk("role", encodeV8String("assistant")),
		vk("body", vobj(vk("parts", encodeV8String("not-an-array")))),
	)
	entries := []sstEntry{
		{userKey: idbTestStringKey("m-1"), seq: 1, value: encodeSSV(good)},
		{userKey: idbTestStringKey("m-2"), seq: 2, value: encodeSSV(shell)},
		{userKey: idbTestStringKey("m-3"), seq: 3, value: encodeSSV(broken)},
		{userKey: idbTestStringKey("garbage"), seq: 4, value: []byte{0xff, 0xff, 0xff}},
	}
	// A later write of the same record must not duplicate the message.
	batches := [][]byte{encodeWriteBatch(10, []wbOp{{key: idbTestStringKey("m-1"), value: encodeSSV(good)}})}
	root := todayStore(t, entries, batches, false)
	ss, err := ParseTodayFile(todayFile(root))
	if err != nil || len(ss) != 1 || len(ss[0].Messages) != 1 {
		t.Fatalf("ParseTodayFile = %+v, err=%v; want one message", ss, err)
	}
	stats := todayStats{partTypes: map[string]int{}, toolCalls: map[string]int{}}
	records, _, _ := readIndexedDb(filepath.Dir(todayFile(root)))
	_ = todaySessions(records, filepath.Dir(todayFile(root)), &stats)
	if stats.unknownPartTypes != 1 || stats.malformedRecords != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestTodayPathMatchAndRegistry(t *testing.T) {
	root := todayStore(t, todayBaseEntries(), nil, false)
	t.Setenv("DEJA_TODAY_ROOT", filepath.Join(root, todayAppDir))
	file := todayFile(root)
	found := false
	for _, h := range Registry() {
		if h.Name != "today" {
			continue
		}
		found = true
		if len(h.Kinds) != 1 || h.Kinds[0].Match == nil || !h.Kinds[0].Match(file) {
			t.Fatalf("today registry kind does not match %s", file)
		}
		ss, err := h.Kinds[0].Parse(file, 0)
		if err != nil || len(ss) != 2 {
			t.Fatalf("registry Parse = %d sessions, err=%v", len(ss), err)
		}
	}
	if !found {
		t.Fatal("today is missing from Registry()")
	}
}

// TestTodayWriteFixture writes the committed conformance fixture when
// DEJA_WRITE_TODAY_FIXTURE_DIR names the repository root. The DEJA_WRITE_
// prefix is what testenv.Scrub keeps, so the variable survives the package's
// environment sweep; ordinary runs skip this.
func TestTodayWriteFixture(t *testing.T) {
	out := os.Getenv("DEJA_WRITE_TODAY_FIXTURE_DIR")
	if out == "" {
		t.Skip("DEJA_WRITE_TODAY_FIXTURE_DIR not set")
	}
	dir := filepath.Join(out, "fixtures", "registry", "today", "http_today-desktop.localhost_0.indexeddb.leveldb")
	writeDoubaoStore(t, dir, todayBaseEntries(), nil, true)
	// The revision fixture is the WAL layer today-rev's second index pass
	// adds beside the committed store: the same synthetic store with its
	// opening message rewritten.
	revDir := filepath.Join(out, "fixtures", "registry", "today-rev", "http_today-desktop.localhost_0.indexeddb.leveldb")
	revised := todayMessageValue("m-u1", todayFixtureConv1, "user", "c-u1", 2,
		1792575407000, 1792575407500, true, todayTextPart("synthetic revised question"))
	batch := encodeWriteBatch(20, []wbOp{{key: idbTestStringKey("m-u1"), value: encodeSSV(revised)}})
	writeDoubaoStore(t, revDir, todayBaseEntries(), [][]byte{batch}, true)
}

func TestTodayDedupMergeAndGapDiagnostics(t *testing.T) {
	// Two records share (conversationId, id): the second is the current value
	// (readIndexedDb keeps the latest), and the reader must index the message
	// once, keeping the richer body and the later update time.
	old := todayMessageValue("m-dup", "conv-dup", "user", "c-old", 1, 1792575407000, 1792575407000, false,
		todayTextPart("short"))
	cur := todayMessageValue("m-dup", "conv-dup", "user", "c-new", 1, 1792575407000, 1792575409000, true,
		todayTextPart("short"), todayTextPart("longer second part"))
	// Two messages share segmentOrder 2 to exercise duplicate-order diagnostics.
	dupA := todayMessageValue("m-a", "conv-dup", "assistant", "c-a", 2, 1792575410000, 1792575410000, true,
		todayTextPart("answer one"))
	dupB := todayMessageValue("m-b", "conv-dup", "assistant", "c-b", 2, 1792575410000, 1792575410000, true,
		todayTextPart("answer two"))
	// A turn with the string form of text and a tool call with an empty name.
	turnStr := todayMessageValue("m-c", "conv-dup", "assistant", "c-c", 3, 1792575420000, 1792575420000, true,
		todayPart("turn", []vkv{
			vk("text", encodeV8String("string-form turn")),
			vk("toolCalls", encodeV8Dense([][]byte{
				todayToolCall("tc-1", "TodayRead", "completed"),
				todayToolCall("tc-2", "  ", "error"),
				encodeV8String("not-an-object"),
			})),
		}))
	// A message with no timestamps and an unknown role; time falls back to
	// updatedAt (also absent) so its message time is the zero time.
	noTime := todayMessageValue("m-d", "conv-dup", "tool", "c-d", 4, 0, 0, true, todayTextPart("no time"))
	// A decorative-only message with isFinal=false is dropped from Messages.
	shell := todayMessageValue("m-e", "conv-dup", "assistant", "c-e", 5, 1792575421000, 1792575421000, false,
		todayPart("reaction", []vkv{vk("reactionKey", encodeV8String("like"))}))
	// messageSegments records: one bool true without a conversationId, one
	// non-bool value, one false.
	segNoConv := vobj(vk("hasMoreOlder", boolV8(true)))
	segWeird := vobj(vk("conversationId", encodeV8String("conv-dup")), vk("hasMoreOlder", encodeV8String("yes")))
	segFalse := todaySegmentValue("conv-dup", "seg-2", false)
	entries := []sstEntry{
		{userKey: idbTestStringKey("dup-old"), seq: 1, value: encodeSSV(old)},
		{userKey: idbTestStringKey("dup-cur"), seq: 2, value: encodeSSV(cur)},
		{userKey: idbTestStringKey("m-a"), seq: 3, value: encodeSSV(dupA)},
		{userKey: idbTestStringKey("m-b"), seq: 4, value: encodeSSV(dupB)},
		{userKey: idbTestStringKey("m-c"), seq: 5, value: encodeSSV(turnStr)},
		{userKey: idbTestStringKey("m-d"), seq: 6, value: encodeSSV(noTime)},
		{userKey: idbTestStringKey("m-e"), seq: 7, value: encodeSSV(shell)},
		{userKey: idbTestStringKey("seg-1"), seq: 8, value: encodeSSV(segNoConv)},
		{userKey: idbTestStringKey("seg-2"), seq: 9, value: encodeSSV(segWeird)},
		{userKey: idbTestStringKey("seg-3"), seq: 10, value: encodeSSV(segFalse)},
	}
	root := todayStore(t, entries, nil, false)
	ss, err := ParseTodayFile(todayFile(root))
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseTodayFile = %d sessions, err=%v", len(ss), err)
	}
	s := ss[0]
	if s.ID != "conv-dup" || s.Harness != "today" || s.Project != "Today CN" {
		t.Fatalf("session = %+v", s)
	}
	// m-d has a zero time; m-e is dropped; duplicate m-dup is one message.
	if len(s.Messages) != 5 {
		t.Fatalf("messages = %d, want 5: %+v", len(s.Messages), s.Messages)
	}
	if s.ToolCalls["TodayRead"] != 1 || s.ToolErrors != 0 {
		t.Fatalf("tool calls = %v, errors = %d; want one TodayRead and no error", s.ToolCalls, s.ToolErrors)
	}
	if s.Title != "short" {
		t.Fatalf("Title = %q", s.Title)
	}
	// The merged m-dup message keeps the richer body (two text parts).
	found := false
	for _, m := range s.Messages {
		if todayContains(m.Text, "longer second part") {
			found = true
			if !todayContains(m.Text, "short") {
				t.Fatalf("merged message lost earlier body: %q", m.Text)
			}
		}
	}
	if !found {
		t.Fatalf("merged message not found in %+v", s.Messages)
	}
	stats := todayStats{partTypes: map[string]int{}, toolCalls: map[string]int{}}
	records, _, _ := readIndexedDb(filepath.Dir(todayFile(root)))
	_ = todaySessions(records, filepath.Dir(todayFile(root)), &stats)
	if stats.duplicateOrders != 1 {
		t.Fatalf("duplicateOrders = %d, want 1", stats.duplicateOrders)
	}
	if stats.olderSegments != 1 || stats.olderConversations != 0 {
		t.Fatalf("gap stats = %+v, want one older segment with no conversation id", stats)
	}
}

func TestTodayRootAndEmptyStores(t *testing.T) {
	// An unset override falls back to the platform userData directory under
	// home; without a home there is no root.
	t.Setenv("DEJA_TODAY_ROOT", "")
	t.Setenv("APPDATA", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := TodayRoot()
	if root == "" || !todayContains(root, "Today CN") {
		t.Fatalf("TodayRoot() = %q, want a Today CN root under home", root)
	}
	// An unreadable store directory yields no sessions rather than an error.
	missing := filepath.Join(t.TempDir(), "missing.indexeddb.leveldb", "000001.log")
	ss, err := ParseTodayFile(missing)
	if err != nil || len(ss) != 0 {
		t.Fatalf("ParseTodayFile(missing) = %d sessions, err=%v", len(ss), err)
	}
	if len(TodayFiles()) != 0 {
		t.Fatalf("TodayFiles() on an empty root = %v", TodayFiles())
	}
	// A zero-time filter returns every session.
	empty := todayStore(t, nil, nil, false)
	t.Setenv("DEJA_TODAY_ROOT", filepath.Join(empty, todayAppDir))
	if got := LoadToday(); len(got) != 0 {
		t.Fatalf("LoadToday() on an empty store = %d sessions", len(got))
	}
	// A store whose only canonical message is a malformed body and a state
	// record counts the conversation as empty.
	bad := vobj(
		vk("id", encodeV8String("m-bad")),
		vk("conversationId", encodeV8String("conv-bad")),
		vk("role", encodeV8String("user")),
		vk("body", vobj(vk("parts", encodeV8String("nope")))),
	)
	state := todayStateValue("conv-bad")
	badRoot := todayStore(t, []sstEntry{
		{userKey: idbTestStringKey("bad"), seq: 1, value: encodeSSV(bad)},
		{userKey: idbTestStringKey("state"), seq: 2, value: encodeSSV(state)},
	}, nil, false)
	ss, _ = ParseTodayFile(todayFile(badRoot))
	if len(ss) != 0 {
		t.Fatalf("malformed-only store produced %d sessions", len(ss))
	}
	stats := todayStats{partTypes: map[string]int{}, toolCalls: map[string]int{}}
	records, _, _ := readIndexedDb(filepath.Dir(todayFile(badRoot)))
	_ = todaySessions(records, filepath.Dir(todayFile(badRoot)), &stats)
	if stats.malformedRecords != 1 || stats.emptyConversations != 1 {
		t.Fatalf("stats = %+v, want 1 malformed and 1 empty conversation", stats)
	}
}

// TodayRoot used the Windows %APPDATA% shape on every host: the darwin branch
// resolved `~/AppData/Roaming/Today CN` instead of the Electron userData
// directory `~/Library/Application Support/Today CN`, so the reader never saw
// a macOS store. Each platform branch is pinned from any host, like
// devinDataDirFor and codeBuddyIDE4RootFor do for theirs.
func TestTodayRootMatchesThePlatformHomes(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	appData := filepath.Join(home, "AppData", "Roaming")
	otherData := filepath.Join(t.TempDir(), "elsewhere")
	for _, tc := range []struct {
		goos string
		want string
	}{
		{"windows", filepath.Join(appData, todayAppDir)},
		{"darwin", filepath.Join(home, "Library", "Application Support", todayAppDir)},
		{"linux", filepath.Join(home, ".config", todayAppDir)},
	} {
		if got := todayRootFor(tc.goos, home, appData, ""); got != tc.want {
			t.Errorf("todayRootFor(%s) = %q, want %q", tc.goos, got, tc.want)
		}
	}
	// The Windows branch ignores XDG_CONFIG_HOME; the POSIX branches honour it
	// when set and fall back to ~/.config only when it is not.
	if got := todayRootFor("windows", home, appData, otherData); got != filepath.Join(appData, todayAppDir) {
		t.Errorf("windows with XDG_CONFIG_HOME = %q, want the APPDATA root", got)
	}
	if got := todayRootFor("linux", home, appData, otherData); got != filepath.Join(otherData, todayAppDir) {
		t.Errorf("linux with XDG_CONFIG_HOME = %q, want %q", got, filepath.Join(otherData, todayAppDir))
	}
	// Windows without APPDATA falls back to the home's Roaming directory.
	if got := todayRootFor("windows", home, "", ""); got != filepath.Join(home, "AppData", "Roaming", todayAppDir) {
		t.Errorf("windows without APPDATA = %q, want the home Roaming root", got)
	}
	// Without a home none of the branches can name a directory.
	for _, goos := range []string{"windows", "darwin", "linux"} {
		if got := todayRootFor(goos, "", "", ""); got != "" {
			t.Errorf("todayRootFor(%s) with no home = %q, want empty", goos, got)
		}
	}
	// TodayRoot follows the host's own branch: on this runner the old
	// APPDATA-only body returned <home>/AppData/Roaming/Today CN on every
	// non-Windows host, which is what this pins against.
	t.Setenv("DEJA_TODAY_ROOT", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", appData)
	want := todayRootFor(runtime.GOOS, Home(), os.Getenv("APPDATA"), "")
	if got := TodayRoot(); got != want {
		t.Errorf("TodayRoot() on %s = %q, want %q", runtime.GOOS, got, want)
	}
}

// A sloppy override (doubled or trailing separators, forward slashes on
// Windows) resolves to the same cleaned shape the store walks join under, as
// every other root override in the package does, and ~ expands first.
func TestTodayRootOverrideIsNormalized(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_TODAY_ROOT", filepath.FromSlash("/tmp/synthetic//today-root/"))
	if got, want := TodayRoot(), filepath.Clean(filepath.FromSlash("/tmp/synthetic/today-root")); got != want {
		t.Fatalf("TodayRoot() = %q, want %q", got, want)
	}
	t.Setenv("DEJA_TODAY_ROOT", "~/today-root")
	if got, want := TodayRoot(), filepath.Join(home, "today-root"); got != want {
		t.Fatalf("TodayRoot(~/today-root) = %q, want %q", got, want)
	}
}

func TestTodayEdgeBranches(t *testing.T) {
	// DEJA_TODAY_ROOT wins over APPDATA.
	root := t.TempDir()
	t.Setenv("DEJA_TODAY_ROOT", root)
	t.Setenv("APPDATA", filepath.Join(t.TempDir(), "ignored"))
	if got := TodayRoot(); got != root {
		t.Fatalf("TodayRoot() = %q, want %q", got, root)
	}
	if !IsTodayLevelDbFile(filepath.Join(root, "IndexedDB", "http_today-desktop.localhost_0.indexeddb.leveldb", "000001.log")) {
		t.Fatal("IsTodayLevelDbFile rejected a file under DEJA_TODAY_ROOT")
	}
	// Neither override nor home yields an empty root.
	t.Setenv("DEJA_TODAY_ROOT", "")
	t.Setenv("APPDATA", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if got := TodayRoot(); got != "" {
		t.Fatalf("TodayRoot() with no home = %q, want empty", got)
	}
	if got := TodayIndexedDbDirs(); got != nil {
		t.Fatalf("TodayIndexedDbDirs() with no root = %v", got)
	}

	if todayIsCanonicalMessage(nil) {
		t.Fatal("nil value treated as a canonical message")
	}
	decodeObj := func(pairs ...vkv) *v8Obj {
		v, err := deserializeV8(vobj(pairs...), 0)
		if err != nil {
			t.Fatal(err)
		}
		o, _ := v8AsObj(v)
		return o
	}
	if todayIsCanonicalMessage(decodeObj(vk("role", encodeV8String("user")))) {
		t.Fatal("message without conversationId accepted")
	}
	if todayIsCanonicalMessage(decodeObj(vk("role", encodeV8String("user")), vk("conversationId", encodeV8String("c")))) {
		t.Fatal("message without body accepted")
	}
	if _, ok := todayNormalize(decodeObj(vk("role", encodeV8String("user"))), &todayStats{}); ok {
		t.Fatal("todayNormalize accepted a non-canonical value")
	}
	if text, ok := todayPartText(decodeObj(vk("messageType", encodeV8String("text"))), "text"); ok || text != "" {
		t.Fatalf("part without content = (%q, %v), want not-ok", text, ok)
	}
	if text, ok := todayPartText(decodeObj(vk("content", vobj())), "unknown_type"); ok || text != "" {
		t.Fatalf("unknown part type = (%q, %v), want not-ok", text, ok)
	}
	// A turn without a toolCalls array contributes no calls.
	todayCollectTools(decodeObj(), &todayMessage{}, &todayStats{})

	// A message with a non-object part, a duplicate with tool calls and a
	// later update, a duplicate with shorter body, and an equal-order tie
	// resolved by time.
	withTools := todayMessageValue("m-t", "conv-edge", "assistant", "c-t", 1, 1792575407000, 1792575407000, true,
		todayPart("turn", []vkv{
			vk("text", encodeV8Dense(stringValues([]string{"first", "second"}))),
			vk("toolCalls", encodeV8Dense([][]byte{todayToolCall("tc-1", "WebSearch", "completed")})),
		}))
	withToolsLater := todayMessageValue("m-t", "conv-edge", "assistant", "c-t", 1, 1792575407000, 1792575408000, true,
		todayPart("turn", []vkv{
			vk("text", encodeV8Dense(stringValues([]string{"first", "second"}))),
			vk("toolCalls", encodeV8Dense([][]byte{todayToolCall("tc-1", "WebSearch", "completed"), todayToolCall("tc-2", "WebFetch", "error")})),
		}))
	shorterDup := todayMessageValue("m-t", "conv-edge", "assistant", "c-t", 1, 1792575407000, 1792575407000, false,
		todayTextPart("only one part"))
	badPart := todayMessageValue("m-badpart", "conv-edge", "user", "c-b", 2, 1792575410000, 1792575410000, true,
		encodeV8String("not-an-object"), todayTextPart("kept"))
	sameOrderEarly := todayMessageValue("m-e", "conv-edge", "user", "c-e1", 3, 1792575420000, 1792575420000, true, todayTextPart("early"))
	sameOrderLate := todayMessageValue("m-f", "conv-edge", "assistant", "c-e2", 3, 1792575425000, 1792575425000, true, todayTextPart("late"))
	// A final message with no text and no timestamp exercises the zero-time
	// fallback in Started/Updated.
	zeroTimeFinal := todayMessageValue("m-z", "conv-edge", "assistant", "c-z", 4, 0, 0, true,
		todayPart("reaction", []vkv{vk("reactionKey", encodeV8String("like"))}))
	entries := []sstEntry{
		{userKey: idbTestStringKey("m-t1"), seq: 1, value: encodeSSV(withTools)},
		{userKey: idbTestStringKey("m-t2"), seq: 2, value: encodeSSV(withToolsLater)},
		{userKey: idbTestStringKey("m-t3"), seq: 3, value: encodeSSV(shorterDup)},
		{userKey: idbTestStringKey("m-bp"), seq: 4, value: encodeSSV(badPart)},
		{userKey: idbTestStringKey("m-e"), seq: 5, value: encodeSSV(sameOrderEarly)},
		{userKey: idbTestStringKey("m-f"), seq: 6, value: encodeSSV(sameOrderLate)},
		{userKey: idbTestStringKey("m-z"), seq: 7, value: encodeSSV(zeroTimeFinal)},
	}
	edgeRoot := todayStore(t, entries, nil, false)
	ss, err := ParseTodayFile(todayFile(edgeRoot))
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseTodayFile = %d sessions, err=%v", len(ss), err)
	}
	s := ss[0]
	if s.ToolCalls["WebSearch"] != 1 || s.ToolCalls["WebFetch"] != 1 || s.ToolErrors != 1 {
		t.Fatalf("merged tool calls = %v, errors = %d", s.ToolCalls, s.ToolErrors)
	}
	if len(s.Messages) != 4 {
		t.Fatalf("messages = %d, want 4 (the zero-time empty final is dropped): %+v", len(s.Messages), s.Messages)
	}
	if s.Messages[1].Text != "kept" {
		t.Fatalf("message with malformed part = %+v", s.Messages[1])
	}
	if !s.Messages[2].Time.Before(s.Messages[3].Time) {
		t.Fatalf("equal-order messages not sorted by time: %+v vs %+v", s.Messages[2], s.Messages[3])
	}
	stats := todayStats{partTypes: map[string]int{}, toolCalls: map[string]int{}}
	records, _, _ := readIndexedDb(filepath.Dir(todayFile(edgeRoot)))
	_ = todaySessions(records, filepath.Dir(todayFile(edgeRoot)), &stats)
	if stats.malformedRecords != 1 {
		t.Fatalf("malformedRecords = %d, want 1 (non-object part)", stats.malformedRecords)
	}

	// A store with no canonical messages has an empty conversation map and no
	// sessions; a zero-time incremental filter returns everything.
	emptyRoot := todayStore(t, []sstEntry{{userKey: idbTestStringKey("cache"), seq: 1, value: encodeSSV(vobj(vk("buster", encodeV8String("x"))))}}, nil, false)
	emptySS, err := ParseTodayFileSince(todayFile(emptyRoot), time.Time{})
	if err != nil || len(emptySS) != 0 {
		t.Fatalf("ParseTodayFileSince(empty) = %d sessions, err=%v", len(emptySS), err)
	}
	all, err := ParseTodayFileSince(todayFile(edgeRoot), time.Time{})
	if err != nil || len(all) != 1 {
		t.Fatalf("ParseTodayFileSince(zero) = %d sessions, err=%v", len(all), err)
	}
	// A store where every message is empty-but-final yields no session.
	onlyEmpty := todayMessageValue("m-empty", "conv-empty", "assistant", "c-x", 1, 0, 0, true)
	onlyRoot := todayStore(t, []sstEntry{{userKey: idbTestStringKey("m-empty"), seq: 1, value: encodeSSV(onlyEmpty)}}, nil, false)
	if ss, _ := ParseTodayFile(todayFile(onlyRoot)); len(ss) != 0 {
		t.Fatalf("zero-time empty session produced %d sessions", len(ss))
	}
}

func TestTodayMessageTimeUsesUpdatedAtAndSinceKeepsBoundary(t *testing.T) {
	// m-e1 was created first and edited later: the session's Updated (and the
	// message's time) must follow updatedAt, not the older createdAt.
	edited := todayMessageValue("m-e1", "conv-time", "user", "c-1", 1, 1792575400000, 1792575410000, true,
		todayTextPart("synthetic edited prompt"))
	answer := todayMessageValue("m-e2", "conv-time", "assistant", "c-2", 2, 1792575405000, 1792575405000, true,
		todayTextPart("synthetic answer"))
	createdOnly := todayMessageValue("m-e3", "conv-created", "user", "c-1", 1, 1792575406000, 0, true,
		todayTextPart("synthetic created only"))
	root := todayStore(t, []sstEntry{
		{userKey: idbTestStringKey("m-e1"), seq: 1, value: encodeSSV(edited)},
		{userKey: idbTestStringKey("m-e2"), seq: 2, value: encodeSSV(answer)},
		{userKey: idbTestStringKey("m-e3"), seq: 3, value: encodeSSV(createdOnly)},
	}, nil, false)
	ss, err := ParseTodayFile(todayFile(root))
	if err != nil || len(ss) != 2 {
		t.Fatalf("ParseTodayFile = %d sessions, err=%v", len(ss), err)
	}
	byID := map[string]model.Session{}
	for _, s := range ss {
		byID[s.ID] = s
	}
	conv := byID["conv-time"]
	if len(conv.Messages) != 2 {
		t.Fatalf("conv-time messages = %d, want 2", len(conv.Messages))
	}
	if want := time.UnixMilli(1792575410000); !conv.Messages[0].Time.Equal(want) {
		t.Fatalf("message time = %v, want updatedAt %v", conv.Messages[0].Time, want)
	}
	if want := time.UnixMilli(1792575410000); !conv.Updated.Equal(want) {
		t.Fatalf("session Updated = %v, want max updatedAt %v", conv.Updated, want)
	}
	if want := time.UnixMilli(1792575406000); !byID["conv-created"].Updated.Equal(want) {
		t.Fatalf("createdAt fallback = %v, want %v", byID["conv-created"].Updated, want)
	}
	// A session updated at exactly the cursor (same millisecond, updatedAt-only
	// change) must not be dropped by a strict After.
	since, err := ParseTodayFileSince(todayFile(root), time.UnixMilli(1792575410000))
	if err != nil || len(since) != 1 || since[0].ID != "conv-time" {
		t.Fatalf("ParseTodayFileSince(boundary) = %d sessions, err=%v; want conv-time", len(since), err)
	}
	inside := time.UnixMilli(1792575410000).Add(400 * time.Microsecond)
	if since, err = ParseTodayFileSince(todayFile(root), inside); err != nil || len(since) != 1 || since[0].ID != "conv-time" {
		t.Fatalf("ParseTodayFileSince(same ms) = %d sessions, err=%v; want conv-time", len(since), err)
	}
	none, err := ParseTodayFileSince(todayFile(root), time.UnixMilli(1792575420000))
	if err != nil || len(none) != 0 {
		t.Fatalf("ParseTodayFileSince(later) = %d sessions, err=%v; want 0", len(none), err)
	}
}

func TestTodayZeroTimestampIsZeroTime(t *testing.T) {
	noTime := todayMessageValue("m-z0", "conv-zero", "user", "c-1", 1, 0, 0, true, todayTextPart("synthetic undated prompt"))
	root := todayStore(t, []sstEntry{{userKey: idbTestStringKey("m-z0"), seq: 1, value: encodeSSV(noTime)}}, nil, false)
	ss, err := ParseTodayFile(todayFile(root))
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseTodayFile = %d sessions, err=%v", len(ss), err)
	}
	s := ss[0]
	if len(s.Messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(s.Messages))
	}
	if !s.Messages[0].Time.IsZero() {
		t.Fatalf("undated message time = %v, want zero time", s.Messages[0].Time)
	}
	if !s.Started.IsZero() || !s.Updated.IsZero() {
		t.Fatalf("session span = (%v, %v), want both zero", s.Started, s.Updated)
	}
}

func TestTodayLevelDbFileMustLiveUnderIndexedDb(t *testing.T) {
	root := todayStore(t, todayBaseEntries(), nil, false)
	t.Setenv("DEJA_TODAY_ROOT", filepath.Join(root, todayAppDir))
	if !IsTodayLevelDbFile(todayFile(root)) {
		t.Fatal("IsTodayLevelDbFile rejected the store under IndexedDB")
	}
	other := filepath.Join(root, "Today CN", "other", "http_today-desktop.localhost_0.indexeddb.leveldb", "000001.ldb")
	if IsTodayLevelDbFile(other) {
		t.Fatalf("IsTodayLevelDbFile accepted %s, which is outside IndexedDB", other)
	}
}

func TestTodaySegmentOrderValidationAndFallback(t *testing.T) {
	type msgSpec struct {
		key, id, cursor, text string
		order                 []byte // nil omits segmentOrder
		at                    int64
	}
	specs := []msgSpec{
		{key: "k-missing", id: "m-missing", cursor: "c-missing", text: "synthetic missing order", at: 1792575401000},
		{key: "k-frac", id: "m-frac", cursor: "c-frac", text: "synthetic fractional order", order: encodeV8Double(2.5), at: 1792575402000},
		{key: "k-inf", id: "m-inf", cursor: "c-inf", text: "synthetic infinite order", order: encodeV8Double(math.Inf(1)), at: 1792575403000},
		{key: "k-huge", id: "m-huge", cursor: "c-huge", text: "synthetic huge order", order: encodeV8Double(1e30), at: 1792575404000},
		{key: "k-nan", id: "m-nan", cursor: "c-nan", text: "synthetic NaN order", order: encodeV8Double(math.NaN()), at: 1792575405000},
		{key: "k-valid", id: "m-valid", cursor: "c-valid", text: "synthetic valid order", order: encodeV8Double(1), at: 1792575401500},
	}
	entries := make([]sstEntry, 0, len(specs))
	for i, s := range specs {
		v := todayMessageOrdered(s.id, "conv-order", "user", s.cursor, s.order, s.at, s.at, true, todayTextPart(s.text))
		entries = append(entries, sstEntry{userKey: idbTestStringKey(s.key), seq: uint64(i + 1), value: encodeSSV(v)})
	}
	root := todayStore(t, entries, nil, false)
	ss, err := ParseTodayFile(todayFile(root))
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseTodayFile = %d sessions, err=%v", len(ss), err)
	}
	s := ss[0]
	want := []string{
		"synthetic missing order",
		"synthetic valid order",
		"synthetic fractional order",
		"synthetic infinite order",
		"synthetic huge order",
		"synthetic NaN order",
	}
	if len(s.Messages) != len(want) {
		t.Fatalf("messages = %d, want %d", len(s.Messages), len(want))
	}
	for i, w := range want {
		if s.Messages[i].Text != w {
			got := make([]string, 0, len(s.Messages))
			for _, m := range s.Messages {
				got = append(got, m.Text)
			}
			t.Fatalf("message %d = %q, want %q\nfull order: %v", i, s.Messages[i].Text, w, got)
		}
	}
	stats := todayStats{partTypes: map[string]int{}, toolCalls: map[string]int{}}
	records, _, _ := readIndexedDb(filepath.Dir(todayFile(root)))
	_ = todaySessions(records, filepath.Dir(todayFile(root)), &stats)
	if stats.duplicateOrders != 0 {
		t.Fatalf("duplicateOrders = %d, want 0 (missing/invalid orders are not positions)", stats.duplicateOrders)
	}
}

func TestTodayCanonicalShapeAndKeyCollision(t *testing.T) {
	decodeObj := func(pairs ...vkv) *v8Obj {
		v, err := deserializeV8(vobj(pairs...), 0)
		if err != nil {
			t.Fatal(err)
		}
		o, _ := v8AsObj(v)
		return o
	}
	goodBody := vobj(vk("parts", encodeV8Dense([][]byte{todayTextPart("synthetic text")})))
	badBody := vobj(vk("parts", encodeV8String("not-an-array")))
	if todayIsCanonicalMessage(decodeObj(
		vk("role", encodeV8String("user")),
		vk("conversationId", encodeV8String("conv-1")),
		vk("id", encodeV8String("")),
		vk("body", goodBody),
	)) {
		t.Fatal("canonical message accepted with an empty id")
	}
	if todayIsCanonicalMessage(decodeObj(
		vk("role", encodeV8String("user")),
		vk("conversationId", encodeV8String("conv-1")),
		vk("id", encodeV8String("m-1")),
		vk("body", badBody),
	)) {
		t.Fatal("canonical message accepted without a parts array")
	}
	if !todayIsCanonicalMessage(decodeObj(
		vk("role", encodeV8String("user")),
		vk("conversationId", encodeV8String("conv-1")),
		vk("id", encodeV8String("m-1")),
		vk("body", goodBody),
	)) {
		t.Fatal("canonical message rejected with id and parts array")
	}

	// A record with an empty id is not indexed (it would fold into every other
	// id-less message of the conversation).
	noID := todayMessageValue("", "conv-noid", "user", "c-1", 1, 1792575407000, 1792575407000, true, todayTextPart("synthetic no id"))
	noIDRoot := todayStore(t, []sstEntry{
		{userKey: idbTestStringKey("no-id"), seq: 1, value: encodeSSV(noID)},
	}, nil, false)
	if ss, err := ParseTodayFile(todayFile(noIDRoot)); err != nil || len(ss) != 0 {
		t.Fatalf("empty-id message produced %d sessions, err=%v", len(ss), err)
	}

	// conversationId "a\x00b" + id "c" and conversationId "a" + id "b\x00c"
	// collide under a NUL-joined map key; the struct key keeps them apart.
	first := todayMessageValue("c", "a\x00b", "user", "c-1", 1, 1792575407000, 1792575407000, true, todayTextPart("synthetic first conversation"))
	second := todayMessageValue("b\x00c", "a", "user", "c-1", 1, 1792575408000, 1792575408000, true, todayTextPart("synthetic second conversation"))
	collRoot := todayStore(t, []sstEntry{
		{userKey: idbTestStringKey("coll-a"), seq: 1, value: encodeSSV(first)},
		{userKey: idbTestStringKey("coll-b"), seq: 2, value: encodeSSV(second)},
	}, nil, false)
	ss, err := ParseTodayFile(todayFile(collRoot))
	if err != nil || len(ss) != 2 {
		t.Fatalf("colliding (conversationId,id) produced %d sessions, err=%v; want 2", len(ss), err)
	}
	wantText := map[string]string{
		"a\x00b": "synthetic first conversation",
		"a":      "synthetic second conversation",
	}
	for _, s := range ss {
		if len(s.Messages) != 1 || s.Messages[0].Text != wantText[s.ID] {
			t.Fatalf("session %q messages = %+v", s.ID, s.Messages)
		}
	}
}

func TestTodayTombstoneDoesNotResurrectMessage(t *testing.T) {
	msgVal := todayMessageValue("m-del", "conv-del", "user", "c-1", 1, 1792575407000, 1792575407000, true,
		todayTextPart("synthetic deleted message"))
	logRoot := todayStore(t,
		[]sstEntry{{userKey: idbTestStringKey("m-del"), seq: 10, value: encodeSSV(msgVal)}},
		[][]byte{encodeWriteBatch(20, []wbOp{{del: true, key: idbTestStringKey("m-del")}})},
		false)
	if ss, err := ParseTodayFile(todayFile(logRoot)); err != nil || len(ss) != 0 {
		t.Fatalf("log tombstone resurrected %d sessions, err=%v", len(ss), err)
	}
	// The same deletion compacted into an SSTable (entry type 0, empty value).
	sstRoot := todayStore(t, []sstEntry{
		{userKey: idbTestStringKey("m-del"), seq: 10, value: encodeSSV(msgVal)},
		{userKey: idbTestStringKey("m-del"), seq: 20, del: true},
	}, nil, false)
	if ss, err := ParseTodayFile(todayFile(sstRoot)); err != nil || len(ss) != 0 {
		t.Fatalf("SST tombstone resurrected %d sessions, err=%v", len(ss), err)
	}
}

// TestTodayUndecodableIsCountedForDiagnostics pins B4: a stored record whose V8
// value the reader cannot decode is skipped, the rest of the store still
// indexes, and the count reaches the diagnostics so doctor can name how much
// stayed out of reach rather than reading a shorter history as none written.
// The blob-spill wrapper (FF 11 01) is a real IndexedDB form whose value lives
// in a side file deja does not read — a guaranteed undecodable record.
func TestTodayUndecodableIsCountedForDiagnostics(t *testing.T) {
	good := todayMessageValue("m-ok", "conv-ok", "user", "c-1", 1, 1792575407000, 1792575407000, true,
		todayTextPart("synthetic readable message"))
	// A live put whose value is the spilled-blob wrapper: unwrapIDBValue
	// rejects it, so no version decodes.
	spilled := []byte{0xff, 0x11, 0x01}
	entries := []sstEntry{
		{userKey: idbTestStringKey("m-ok"), seq: 1, value: encodeSSV(good)},
		{userKey: idbTestStringKey("m-spilled"), seq: 2, value: spilled},
	}
	root := todayStore(t, entries, nil, false)
	t.Setenv("DEJA_TODAY_ROOT", filepath.Join(root, todayAppDir))
	dir := filepath.Dir(todayFile(root))

	records, undecodable, _ := readIndexedDb(dir)
	if undecodable != 1 {
		t.Fatalf("readIndexedDb undecodable = %d, want 1; records=%d", undecodable, len(records))
	}
	// The readable conversation still yields its session.
	ss, err := ParseTodayFile(todayFile(root))
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseTodayFile = %d sessions, err=%v; want the readable one", len(ss), err)
	}
	// parseTodayStore folds the same count into the stats it hands the loader.
	_, stats := parseTodayStore(dir)
	if stats.undecodable != 1 {
		t.Fatalf("stats.undecodable = %d, want 1", stats.undecodable)
	}
	// TodayUndecodable is the exported diagnostic the doctor row reads.
	if got := TodayUndecodable(); got != 1 {
		t.Fatalf("TodayUndecodable() = %d, want 1", got)
	}

	// A store whose records all decode reports none undecodable.
	cleanRoot := todayStore(t, []sstEntry{{userKey: idbTestStringKey("m-ok"), seq: 1, value: encodeSSV(good)}}, nil, false)
	t.Setenv("DEJA_TODAY_ROOT", filepath.Join(cleanRoot, todayAppDir))
	if got := TodayUndecodable(); got != 0 {
		t.Fatalf("TodayUndecodable() on a healthy store = %d, want 0", got)
	}
}
