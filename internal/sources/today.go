package sources

// Today (Today CN desktop, ai.today.desktop.app.cn) is an Electron app, so it
// keeps its Chromium IndexedDB LevelDB directory under its Electron userData
// directory: `%APPDATA%\Today CN\IndexedDB\http_today-desktop.localhost_0.indexeddb.leveldb`
// on Windows, `~/Library/Application Support/Today CN/...` on macOS and
// `~/.config/Today CN/...` elsewhere (see TodayRoot and the sibling Doubao
// resolver in doubao.go). The three-layer decoder in doubao_leveldb.go and
// doubao_idb.go is reused as is; this file locates the store and reads
// Today's Dexie `canonicalMessages` records out of the decoded values.
//
// Each canonicalMessages value carries:
//
//   - {id, conversationId, cursor, role, state, isFinal, createdAt, updatedAt,
//     body: {parts: [...]}, scopeKey, segmentId, segmentOrder, ...}
//   - body.parts[].messageType picks the payload inside content: text, turn
//     (with toolCalls[{toolCallId, toolName, status}]), file, system_event,
//     linkPreview, tail_bubble, idea_recommendation_card, message_actions,
//     reaction.
//
// Records are identified by their value shape rather than their object-store
// number, which Dexie assigns on first creation and can drift. Only canonical
// messages are turned into model.Messages; conversationState, messageSegments
// and conversationCacheMetadata supply ordering and truncation diagnostics.
// The source stores no local titles, tool arguments or results, reasoning,
// model, cwd or token usage, and 76/79 real conversations have older segments
// that were never cached locally.

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

const (
	// TodayIndexedDbSuffix ends Today's Chromium IndexedDB directory.
	TodayIndexedDbSuffix = ".indexeddb.leveldb"
	todayOriginPrefix    = "http_today-desktop.localhost_"
	todayAppDir          = "Today CN"
	todayIndexedDbDir    = "IndexedDB"
	todayMaxDepthWalk    = 6
)

var todayPartTypes = map[string]bool{
	"text":                     true,
	"turn":                     true,
	"file":                     true,
	"system_event":             true,
	"linkPreview":              true,
	"tail_bubble":              true,
	"idea_recommendation_card": true,
	"message_actions":          true,
	"reaction":                 true,
}

// TodayRoot returns the Today CN user-data root. DEJA_TODAY_ROOT replaces it.
func TodayRoot() string {
	if p := strings.TrimSpace(os.Getenv("DEJA_TODAY_ROOT")); p != "" {
		return filepath.Clean(expandTilde(p))
	}
	return todayRootFor(runtime.GOOS, Home(), os.Getenv("APPDATA"), ospaths.XDGConfigHome())
}

// todayRootFor is TodayRoot with the platform and its homes spelled out, so
// the darwin and windows branches are covered from any host the same way
// devinDataDirFor and codeBuddyIDE4RootFor are. Today CN is an Electron app,
// so its userData directory is `%APPDATA%\Today CN` on Windows,
// `~/Library/Application Support/Today CN` on macOS, and under the XDG config
// home (`~/.config/Today CN` by default) elsewhere.
func todayRootFor(goos, home, appData, xdgConfig string) string {
	switch goos {
	case "windows":
		appData = strings.TrimSpace(appData)
		if appData != "" {
			return filepath.Join(appData, todayAppDir)
		}
		if home == "" {
			return ""
		}
		return filepath.Join(home, "AppData", "Roaming", todayAppDir)
	case "darwin":
		if home == "" {
			return ""
		}
		return filepath.Join(home, "Library", "Application Support", todayAppDir)
	default:
		cfg := strings.TrimSpace(xdgConfig)
		if cfg != "" {
			return filepath.Join(cfg, todayAppDir)
		}
		if home == "" {
			return ""
		}
		return filepath.Join(home, ".config", todayAppDir)
	}
}

// TodayIndexedDbDirs lists the chat window's IndexedDB LevelDB directories
// under the root. A matched database directory is not descended into.
func TodayIndexedDbDirs() []string {
	root := TodayRoot()
	if root == "" {
		return nil
	}
	idbRoot := filepath.Join(root, todayIndexedDbDir)
	var dirs []string
	_ = filepath.WalkDir(idbRoot, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil //nolint: nilerr // skip unreadable directories
		}
		if !d.IsDir() {
			return nil
		}
		base := d.Name()
		if strings.HasSuffix(base, TodayIndexedDbSuffix) && strings.HasPrefix(base, todayOriginPrefix) {
			dirs = append(dirs, p)
			return filepath.SkipDir
		}
		if rel, err := filepath.Rel(idbRoot, p); err == nil && rel != "." {
			if depth := strings.Count(rel, string(filepath.Separator)) + 1; depth >= todayMaxDepthWalk {
				return filepath.SkipDir
			}
		}
		return nil
	})
	sort.Strings(dirs)
	return dirs
}

// TodayFiles lists the LevelDB files the parser reads, one path per change
// the walk can notice. Directories are not listed: surfaces that size a store
// count regular files.
func TodayFiles() []string {
	var out []string
	for _, dir := range TodayIndexedDbDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.Type().IsRegular() {
				continue
			}
			if ingestio.HasExt(e.Name(), ".ldb", ".log") {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
	}
	sort.Strings(out)
	return out
}

// IsTodayLevelDbFile reports whether p is one of Today's chat database files.
func IsTodayLevelDbFile(p string) bool {
	if !ingestio.HasExt(p, ".ldb", ".log") {
		return false
	}
	base := filepath.Base(filepath.Dir(p))
	if !strings.HasSuffix(base, TodayIndexedDbSuffix) || !strings.HasPrefix(base, todayOriginPrefix) {
		return false
	}
	root := TodayRoot()
	if root == "" {
		return false
	}
	// TodayIndexedDbDirs only walks <root>/IndexedDB; a same-named directory
	// anywhere else under the root is not the store the walk would list.
	return ingestio.UnderRoot(p, filepath.Join(root, todayIndexedDbDir))
}

// todayStats counts what a store read left on the floor, for tests and
// diagnostics.
type todayStats struct {
	partTypes          map[string]int
	toolCalls          map[string]int
	toolErrors         int
	olderSegments      int
	olderConversations int
	emptyConversations int
	malformedRecords   int
	duplicateOrders    int
	unknownPartTypes   int
	// undecodable is how many stored records the V8 reader could not decode
	// at all. It is the count readIndexedDb handed back, kept here so the
	// doctor row can name how much of a store stayed out of reach.
	undecodable int
}

// todayMessage is one canonicalMessages record after value-shape extraction.
type todayMessage struct {
	conversationID string
	id             string
	cursor         string
	role           string
	isFinal        bool
	order          int64
	hasOrder       bool
	createdAt      int64
	updatedAt      int64
	body           []string
	toolCalls      map[string]int
	toolErrors     int
}

// todayIsCanonicalMessage recognises a canonicalMessages value by its field
// shape rather than by an object-store number that Dexie may renumber. A
// message needs a non-empty id and a parts array; both are required by the
// reader (the id names the record, body.parts holds its content).
func todayIsCanonicalMessage(obj *v8Obj) bool {
	if obj == nil {
		return false
	}
	if role, ok := v8StringAt(obj, "role"); !ok || role == "" {
		return false
	}
	if _, ok := v8StringAt(obj, "conversationId"); !ok {
		return false
	}
	if id, ok := v8StringAt(obj, "id"); !ok || id == "" {
		return false
	}
	body, ok := v8AsObjAt(obj, "body")
	if !ok {
		return false
	}
	_, ok = v8ArrAt(body, "parts")
	return ok
}

// todayLooksCanonical is the looser shape a malformed canonicalMessages record
// still has (role, conversationId, body object). The diagnostics count it as
// malformed instead of silently dropping it.
func todayLooksCanonical(obj *v8Obj) bool {
	if obj == nil {
		return false
	}
	if role, ok := v8StringAt(obj, "role"); !ok || role == "" {
		return false
	}
	if _, ok := v8StringAt(obj, "conversationId"); !ok {
		return false
	}
	_, ok := v8AsObjAt(obj, "body")
	return ok
}

// todayPartText extracts the human-readable text of one body part. Decorative
// parts (reactions, message actions, idea cards) carry no transcript text;
// they are counted in stats but not turned into placeholder text.
func todayPartText(po *v8Obj, mt string) (string, bool) {
	content, ok := v8AsObjAt(po, "content")
	if !ok {
		return "", false
	}
	switch mt {
	case "text":
		s, _ := v8StringAt(content, "text")
		return strings.TrimSpace(s), true
	case "turn":
		// Today writes turn.text either as a string or as string[].
		var parts []string
		if arr, ok := v8ArrAt(content, "text"); ok {
			for _, item := range arr {
				if s, ok := item.(string); ok {
					if s = strings.TrimSpace(s); s != "" {
						parts = append(parts, s)
					}
				}
			}
		} else if s, ok := v8StringAt(content, "text"); ok {
			if s = strings.TrimSpace(s); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n"), true
	case "system_event":
		if data, ok := v8AsObjAt(content, "data"); ok {
			s, _ := v8StringAt(data, "text")
			return strings.TrimSpace(s), true
		}
	case "file":
		var parts []string
		for _, key := range []string{"filename", "title", "summary"} {
			if s, ok := v8StringAt(content, key); ok {
				if s = strings.TrimSpace(s); s != "" {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, " "), true
	case "linkPreview":
		var parts []string
		for _, key := range []string{"title", "description", "url"} {
			if s, ok := v8StringAt(content, key); ok {
				if s = strings.TrimSpace(s); s != "" {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, " "), true
	case "tail_bubble":
		s, _ := v8StringAt(content, "title")
		return strings.TrimSpace(s), true
	case "idea_recommendation_card", "message_actions", "reaction":
		// Decorative parts carry metadata but no transcript text; the parent
		// message is still indexed when its other parts have text.
		return "", true
	}
	return "", false
}

// todayCollectTools reads toolCalls from a turn part. Today records only
// toolCallId, toolName and status — arguments and results are server-side.
func todayCollectTools(content *v8Obj, msg *todayMessage, stats *todayStats) {
	calls, ok := v8ArrAt(content, "toolCalls")
	if !ok {
		return
	}
	for _, item := range calls {
		to, ok := v8AsObj(item)
		if !ok {
			continue
		}
		name, _ := v8StringAt(to, "toolName")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if stats.toolCalls != nil {
			stats.toolCalls[name]++
		}
		if msg.toolCalls == nil {
			msg.toolCalls = map[string]int{}
		}
		msg.toolCalls[name]++
		status, _ := v8StringAt(to, "status")
		if status == "error" {
			msg.toolErrors++
			stats.toolErrors++
		}
	}
}

// todayNormalize turns one canonicalMessages value into a message.
func todayNormalize(obj *v8Obj, stats *todayStats) (todayMessage, bool) {
	if !todayIsCanonicalMessage(obj) {
		return todayMessage{}, false
	}
	msg := todayMessage{}
	msg.conversationID, _ = v8StringAt(obj, "conversationId")
	msg.id, _ = v8StringAt(obj, "id")
	msg.cursor, _ = v8StringAt(obj, "cursor")
	msg.role, _ = v8StringAt(obj, "role")
	if fin, ok := obj.get("isFinal"); ok {
		msg.isFinal, _ = fin.(bool)
	}
	if v, ok := obj.get("segmentOrder"); ok {
		msg.order, msg.hasOrder = todaySegmentOrder(v)
	}
	msg.createdAt, _ = v8TimeAt(obj, "createdAt")
	msg.updatedAt, _ = v8TimeAt(obj, "updatedAt")

	body, _ := v8AsObjAt(obj, "body")
	parts, ok := v8ArrAt(body, "parts")
	if !ok {
		return todayMessage{}, false
	}
	for _, item := range parts {
		po, ok := v8AsObj(item)
		if !ok {
			stats.malformedRecords++
			continue
		}
		mt, _ := v8StringAt(po, "messageType")
		if stats.partTypes != nil {
			stats.partTypes[mt]++
		}
		if !todayPartTypes[mt] {
			stats.unknownPartTypes++
			continue
		}
		text, known := todayPartText(po, mt)
		if known && text != "" {
			msg.body = append(msg.body, text)
		}
		if mt == "turn" {
			if content, ok := v8AsObjAt(po, "content"); ok {
				todayCollectTools(content, &msg, stats)
			}
		}
	}
	return msg, true
}

// todayCollectMessages reads each record's current value (readIndexedDb keeps
// every write version, but the last one is Today's live value) and folds
// duplicate message ids within a conversation instead of indexing them twice.
func todayCollectMessages(records []idbRecord, stats *todayStats) map[string][]todayMessage {
	byKey := map[todayMessageKey]todayMessage{}
	order := []todayMessageKey{}
	for _, rec := range records {
		if rec.deleted {
			continue
		}
		obj := v8AsObjOrNil(rec.value)
		// Value-shape recognition: only canonicalMessages carry role,
		// conversationId, id, body and body.parts; ignore conversationState,
		// messageSegments, conversationCacheMetadata and cache keys.
		if !todayIsCanonicalMessage(obj) {
			continue
		}
		msg, ok := todayNormalize(obj, stats)
		if !ok {
			continue
		}
		if msg.conversationID == "" || msg.id == "" {
			continue
		}
		key := todayMessageKey{conversationID: msg.conversationID, id: msg.id}
		prev, seen := byKey[key]
		if !seen {
			order = append(order, key)
			byKey[key] = msg
			continue
		}
		if len(msg.body) > len(prev.body) {
			prev.body = msg.body
		}
		// Two records for one message id describe the same turn: take the
		// larger count per tool rather than summing, so a duplicate never
		// doubles a call.
		for name, n := range msg.toolCalls {
			if prev.toolCalls == nil {
				prev.toolCalls = map[string]int{}
			}
			if n > prev.toolCalls[name] {
				prev.toolCalls[name] = n
			}
		}
		if msg.toolErrors > prev.toolErrors {
			prev.toolErrors = msg.toolErrors
		}
		if msg.isFinal {
			prev.isFinal = true
		}
		if msg.updatedAt > prev.updatedAt {
			prev.updatedAt = msg.updatedAt
		}
		if msg.createdAt > prev.createdAt {
			prev.createdAt = msg.createdAt
		}
		if !prev.hasOrder && msg.hasOrder {
			prev.order, prev.hasOrder = msg.order, true
		}
		byKey[key] = prev
	}
	byConv := map[string][]todayMessage{}
	for _, key := range order {
		msg := byKey[key]
		byConv[msg.conversationID] = append(byConv[msg.conversationID], msg)
	}
	return byConv
}

// todayMessageKey is the identity of one canonicalMessages record. A struct
// key keeps distinct (conversationId, id) pairs apart even when either string
// contains the NUL a concatenated key would use as its separator.
type todayMessageKey struct {
	conversationID string
	id             string
}

// todaySegmentOrder reads segmentOrder as an exact int64 ordering key: only a
// finite integer inside int64 counts. A missing or malformed value leaves the
// message to be ordered by time and cursor instead.
func todaySegmentOrder(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case float64:
		return todayOrderFromFloat(x)
	case idbKeyDouble:
		return todayOrderFromFloat(float64(x))
	}
	return 0, false
}

func todayOrderFromFloat(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
		return 0, false
	}
	// -2^63 is exactly representable; 2^63 is one past math.MaxInt64.
	if f < -(1<<63) || f >= 1<<63 {
		return 0, false
	}
	return int64(f), true
}

// todayCollectGaps reads messageSegments records for hasMoreOlder flags.
func todayCollectGaps(records []idbRecord, stats *todayStats) {
	seen := map[string]bool{}
	for _, rec := range records {
		if rec.deleted {
			continue
		}
		obj, ok := v8AsObj(rec.value)
		if !ok {
			continue
		}
		v, ok := obj.get("hasMoreOlder")
		if !ok {
			continue
		}
		more, ok := v.(bool)
		if !ok || !more {
			continue
		}
		stats.olderSegments++
		convID, _ := v8StringAt(obj, "conversationId")
		if convID != "" && !seen[convID] {
			seen[convID] = true
			stats.olderConversations++
		}
	}
}

func v8AsObjOrNil(v any) *v8Obj {
	o, _ := v8AsObj(v)
	return o
}

// todayMessageTime returns the best timestamp for a message: the latest
// updatedAt it carries, falling back to its createdAt when it has none.
func todayMessageTime(msg todayMessage) int64 {
	if msg.updatedAt > 0 {
		return msg.updatedAt
	}
	return msg.createdAt
}

// todaySessions assembles the decoded messages into one session per
// conversation with at least one readable message.
func todaySessions(records []idbRecord, dir string, stats *todayStats) []model.Session {
	byConv := todayCollectMessages(records, stats)
	todayCollectGaps(records, stats)

	ids := make([]string, 0, len(byConv))
	for id := range byConv {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	// Count canonicalMessages malformed records once per record, so a store
	// with duplicate LevelDB versions is not counted twice in diagnostics.
	allConvIDs := map[string]bool{}
	for _, rec := range records {
		if rec.deleted {
			continue
		}
		obj := v8AsObjOrNil(rec.value)
		if todayIsCanonicalMessage(obj) {
			if convID, _ := v8StringAt(obj, "conversationId"); convID != "" {
				allConvIDs[convID] = true
			}
			continue
		}
		// A message-shaped value that lacks its id or parts array is a
		// malformed canonicalMessages record, not a conversationState row.
		if todayLooksCanonical(obj) {
			if convID, _ := v8StringAt(obj, "conversationId"); convID != "" {
				allConvIDs[convID] = true
			}
			stats.malformedRecords++
			continue
		}
		// conversationState marks a conversation known to Today even when
		// no cached canonicalMessages survive for it.
		if convID, ok := v8StringAt(obj, "conversationId"); ok && convID != "" {
			if _, hasState := obj.get("activeSegmentId"); hasState {
				allConvIDs[convID] = true
			}
		}
	}
	for convID := range allConvIDs {
		if len(byConv[convID]) == 0 {
			stats.emptyConversations++
		}
	}

	var sessions []model.Session
	for _, convID := range ids {
		msgs := byConv[convID]
		sort.SliceStable(msgs, func(i, j int) bool {
			a, b := msgs[i], msgs[j]
			if a.hasOrder && b.hasOrder && a.order != b.order {
				return a.order < b.order
			}
			at, bt := todayMessageTime(a), todayMessageTime(b)
			if at != bt {
				return at < bt
			}
			return a.cursor < b.cursor
		})
		session := model.Session{
			Harness: "today",
			ID:      convID,
			Path:    dir,
			// A chat app has no working directory; the constant keeps the
			// sessions groupable under their source.
			Project: "Today CN",
		}
		var started, updated int64
		for _, msg := range msgs {
			text := strings.Join(msg.body, "\n")
			ts := todayMessageTime(msg)
			if text == "" && (ts == 0 || !msg.isFinal) {
				continue
			}
			role := msg.role
			if role != "user" && role != "assistant" && role != "system" {
				role = "assistant"
			}
			// A message the store left undated has no time at all, rather
			// than the epoch: 1970 would sort and filter as a real date.
			var when time.Time
			if ts > 0 {
				when = time.UnixMilli(ts)
				if started == 0 || ts < started {
					started = ts
				}
				if ts > updated {
					updated = ts
				}
			}
			session.Messages = append(session.Messages, model.Message{
				Role: role,
				Text: capParsedMessage(text),
				Time: when,
			})
			for name, n := range msg.toolCalls {
				toolName := name
				for range n {
					session.AddToolCall(toolName, false)
				}
			}
			session.ToolErrors += msg.toolErrors
		}
		if len(session.Messages) == 0 {
			continue
		}
		// Verify that segmentOrder had no duplicates inside one conversation.
		seenOrder := map[int64]bool{}
		for _, msg := range msgs {
			if !msg.hasOrder {
				continue
			}
			if seenOrder[msg.order] {
				stats.duplicateOrders++
			}
			seenOrder[msg.order] = true
		}
		// The span falls back to the first/last dated message; a session whose
		// messages carry no timestamp keeps the zero time on both ends.
		if started > 0 {
			session.Started = time.UnixMilli(started)
		} else {
			session.Started = todayFirstDatedMessage(session.Messages)
		}
		if updated > 0 {
			session.Updated = time.UnixMilli(updated)
		} else {
			session.Updated = todayLastDatedMessage(session.Messages)
		}
		// Today stores no local conversation titles; the opening user turn is
		// the only stable human-readable handle in the transcript.
		for _, m := range session.Messages {
			if m.Role == "user" && m.Text != "" {
				session.Title = todayFirstLine(m.Text)
				break
			}
		}
		sessions = append(sessions, session)
	}
	sort.SliceStable(sessions, func(i, j int) bool {
		return sessions[i].Updated.After(sessions[j].Updated)
	})
	return sessions
}

func todayFirstLine(s string) string {
	first, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(first)
}

func todayFirstDatedMessage(msgs []model.Message) time.Time {
	for _, m := range msgs {
		if !m.Time.IsZero() {
			return m.Time
		}
	}
	return time.Time{}
}

func todayLastDatedMessage(msgs []model.Message) time.Time {
	for _, m := range slices.Backward(msgs) {
		if !m.Time.IsZero() {
			return m.Time
		}
	}
	return time.Time{}
}

// parseTodayStore reads one IndexedDB LevelDB directory into sessions. An
// unreadable store yields no sessions rather than an error, matching how the
// other store-level readers treat a directory mid-write.
func parseTodayStore(dir string) ([]model.Session, todayStats) {
	stats := todayStats{partTypes: map[string]int{}, toolCalls: map[string]int{}}
	records, undecodable, _ := readIndexedDb(dir)
	stats.undecodable = undecodable
	ss := todaySessions(records, dir, &stats)
	return ss, stats
}

// ParseTodayDir reads the Today chat database held in dir.
func ParseTodayDir(dir string) ([]model.Session, error) {
	ss, _ := parseTodayStore(dir)
	return ss, nil
}

// TodayUndecodable counts the Today data records whose stored value could not
// be decoded. The session reader skips such a record and still yields every
// conversation it holds; the count is what lets doctor name how much of a
// store stayed out of reach.
func TodayUndecodable() int {
	n := 0
	for _, dir := range TodayIndexedDbDirs() {
		_, undecodable, _ := readIndexedDb(dir)
		n += undecodable
	}
	return n
}

// ParseTodayFile parses the database a LevelDB file belongs to. The walk
// hands over individual files, but the store is the directory: any file's
// change re-reads it whole.
func ParseTodayFile(path string) ([]model.Session, error) {
	return ParseTodayDir(filepath.Dir(path))
}

// ParseTodayFileSince is the incremental read: sessions updated at or after t.
// The compare keeps the boundary millisecond: a session whose only change was
// a later updatedAt inside the cursor's millisecond must not be dropped by a
// strict After, so the cursor is floored to the store's millisecond precision
// and the boundary itself is included.
func ParseTodayFileSince(path string, t time.Time) ([]model.Session, error) {
	ss, err := ParseTodayFile(path)
	if err != nil || t.IsZero() {
		return ss, err
	}
	cutoff := t.Truncate(time.Millisecond)
	var out []model.Session
	for _, s := range ss {
		if !s.Updated.Before(cutoff) {
			out = append(out, s)
		}
	}
	return out, nil
}

// LoadToday reads every Today chat database on this machine.
func LoadToday() []model.Session {
	dirs := TodayIndexedDbDirs()
	out := make([]model.Session, 0, len(dirs))
	for _, dir := range dirs {
		ss, err := ParseTodayDir(dir)
		out = append(out, storeRead(dir, ss, err)...)
	}
	return out
}
