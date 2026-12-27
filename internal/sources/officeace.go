package sources

// OfficeAce (OfficeAce 1.13.0, Electron 45.1.0) writes its conversation
// events under a per-user runtime data directory, not Electron's userData:
//
//	~/.office-claw/runtime/data/conversation-events/<sha256(threadId)>/thread.json
//	~/.office-claw/runtime/data/conversation-events/<sha256(threadId)>/<lo>-<hi>.json
//	~/.office-claw/runtime/data/storage.sqlite   (read-only metadata:
//	                                              oc_kv_hash rows keyed
//	                                              office-claw:thread:<threadId>)
//
// The base is $OFFICE_CLAW_DATA_DIR when set, else ~/.office-claw, and the
// data directory sits at <base>/runtime/data — the same resolution the app
// itself uses. A portable install keeps the same tree under <install>/data;
// on Windows the app records <install> as the HKCU InstallDir value so deja
// discovers that store automatically, and DEJA_OFFICEACE_ROOT pointing at the
// data directory remains the explicit way to reach it everywhere. The older
// ~/.office-claw/data location stays a secondary candidate when it exists,
// and DEJA_HOME_ROOTS extra homes contribute their runtime/data store.
//
// Each shard is a JSON array of conversation events:
//
//	{"type":"conversation.event","protocolVersion":1,"threadId":...,"turnId":...,
//	 "seq":1,"eventId":...,"timestamp":1795613074199,"kind":"turn.started"|"agent.message"|"turn.finished",
//	 "payload":{...}}
//
// Assistant text arrives as incremental stream chunks (payload.type == "text",
// origin == "stream"), thinking as incremental system_info envelopes whose
// content is an inner JSON string (inner.type == "thinking",
// mergeStrategy == "append"). tool_use / tool_result pairs share toolCallId.
// SQLite also materialises messages, but truncates tool_result.detail, so the
// event shards are authoritative for conversation bodies and SQLite is read
// only for the thread's title, cwd, creation and preferred model.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

const (
	officeAceEventsDir  = "conversation-events"
	officeAceThreadFile = "thread.json"
	officeAceDBFile     = "storage.sqlite"
	officeAceEnvDataDir = "OFFICE_CLAW_DATA_DIR"
	officeAceEnvRoot    = "DEJA_OFFICEACE_ROOT"
)

// officeAceInstallDir resolves the data directory of a portable Windows
// OfficeAce install (<install>/data, holding conversation-events/ and
// storage.sqlite) from the location the app records at install time. It is
// indirected so a test can say a portable install is present (or absent)
// without touching the real registry; off Windows it answers "".
var officeAceInstallDir = readOfficeAceInstallDirRegistry

// officeAceInstallDataDir turns a recorded install root into the data
// directory to probe: blank, quoted or unusable values and installs with no
// <install>/data/conversation-events beside them yield "" so the candidate is
// skipped, never an error.
func officeAceInstallDataDir(install string) string {
	install = strings.Trim(strings.TrimSpace(install), `"`)
	if install == "" {
		return ""
	}
	data := filepath.Clean(filepath.Join(expandTilde(install), "data"))
	if fi, err := os.Stat(filepath.Join(data, officeAceEventsDir)); err != nil || !fi.IsDir() {
		return ""
	}
	return data
}

// OfficeAceDataDir returns the directory holding conversation-events/ and
// storage.sqlite. DEJA_OFFICEACE_ROOT points at the data directory itself (the
// way to reach a portable install's <install>/data); OFFICE_CLAW_DATA_DIR
// names the base the app treats as ~/.office-claw, whose store is at
// base/runtime/data.
func OfficeAceDataDir() string {
	if p := strings.TrimSpace(os.Getenv(officeAceEnvRoot)); p != "" {
		return filepath.Clean(expandTilde(p))
	}
	if p := strings.TrimSpace(os.Getenv(officeAceEnvDataDir)); p != "" {
		return filepath.Join(expandTilde(p), "runtime", "data")
	}
	return filepath.Join(Home(), ".office-claw", "runtime", "data")
}

// OfficeAceEventRoots lists every conversation-events root to discover,
// primary first. An explicit root override (either env var) is the whole
// answer; otherwise the primary default root is followed by the legacy
// ~/.office-claw/data location, the Windows portable install's <install>/data
// when the registry names one, and each extra home's runtime/data store,
// candidates only when they exist. Order is deterministic and deduplicated.
func OfficeAceEventRoots() []string {
	primary := filepath.Join(OfficeAceDataDir(), officeAceEventsDir)
	if strings.TrimSpace(os.Getenv(officeAceEnvRoot)) != "" || strings.TrimSpace(os.Getenv(officeAceEnvDataDir)) != "" {
		return []string{primary}
	}
	out := []string{primary}
	seen := map[string]bool{filepath.Clean(primary): true}
	addDir := func(cand string) {
		clean := filepath.Clean(cand)
		if seen[clean] {
			return
		}
		if fi, err := os.Stat(clean); err == nil && fi.IsDir() {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	// The layout deja assumed before the runtime/data one was measured; kept
	// so an older store beside the same home is still discovered.
	addDir(filepath.Join(Home(), ".office-claw", "data", officeAceEventsDir))
	// A portable Windows install keeps the same tree under <install>/data; the
	// app records <install> as HKCU InstallDir, which officeAceInstallDir
	// resolves (empty off Windows or without the registry entry).
	if data := officeAceInstallDir(); data != "" {
		addDir(filepath.Join(data, officeAceEventsDir))
	}
	for _, home := range extraHomeRoots() {
		addDir(filepath.Join(home, ".office-claw", "runtime", "data", officeAceEventsDir))
	}
	return out
}

// OfficeAceEventFiles lists every event shard under all known roots.
func OfficeAceEventFiles() []string {
	roots := OfficeAceEventRoots()
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		out = append(out, walkFiles(root, func(p string) bool {
			dir := filepath.Dir(p)
			return filepath.Base(dir) != officeAceEventsDir && isOfficeAceShard(filepath.Base(p))
		})...)
	}
	return out
}

func officeAceShardSpan(base string) (int64, bool) {
	loStr, hiStr, ok := strings.Cut(base, "-")
	if !ok || loStr == "" || hiStr == "" {
		return 0, false
	}
	hiStr = strings.TrimSuffix(hiStr, filepath.Ext(hiStr))
	lo, err1 := strconv.ParseInt(loStr, 10, 64)
	hi, err2 := strconv.ParseInt(hiStr, 10, 64)
	if err1 != nil || err2 != nil || lo < 0 || hi < lo {
		return 0, false
	}
	return lo, true
}

func isOfficeAceShard(base string) bool {
	if !ingestio.HasExt(base, ".json") || base == officeAceThreadFile {
		return false
	}
	_, ok := officeAceShardSpan(base)
	return ok
}

// IsOfficeAceEventFile reports whether p is an OfficeAce event shard under a
// discovered conversation-events root.
func IsOfficeAceEventFile(p string) bool {
	if p == "" || !isOfficeAceShard(filepath.Base(p)) {
		return false
	}
	parent := filepath.Base(filepath.Dir(filepath.Dir(p)))
	clean := filepath.Clean(p)
	for _, root := range OfficeAceEventRoots() {
		if parent == officeAceEventsDir && ingestio.UnderRoot(clean, root) {
			return true
		}
	}
	return false
}

// OfficeAceDB returns the metadata database beside the primary event store.
func OfficeAceDB() string { return filepath.Join(OfficeAceDataDir(), officeAceDBFile) }

// OfficeAceDBs lists the storage.sqlite beside every discovered
// conversation-events root, mirroring OfficeAceEventRoots.
func OfficeAceDBs() []string {
	var out []string
	seen := map[string]bool{}
	for _, root := range OfficeAceEventRoots() {
		db := filepath.Clean(filepath.Join(filepath.Dir(root), officeAceDBFile))
		if seen[db] {
			continue
		}
		seen[db] = true
		out = append(out, db)
	}
	return out
}

// IsOfficeAceDB reports whether p is a metadata database beside one of the
// discovered event roots, not only the primary one.
func IsOfficeAceDB(p string) bool {
	if p == "" {
		return false
	}
	clean := filepath.Clean(p)
	return slices.Contains(OfficeAceDBs(), clean)
}

// officeAceDBForDir returns the storage.sqlite beside the conversation-events
// root that holds a thread directory: each root keeps its own metadata
// database, so a thread under a secondary root reads that root's database.
// The primary database is the fallback for a directory outside any root.
func officeAceDBForDir(dir string) string {
	root := filepath.Dir(filepath.Clean(dir))
	if filepath.Base(root) == officeAceEventsDir {
		return filepath.Join(filepath.Dir(root), officeAceDBFile)
	}
	return OfficeAceDB()
}

type officeAceEnvelope struct {
	Type            string          `json:"type"`
	ProtocolVersion int             `json:"protocolVersion"`
	ThreadID        string          `json:"threadId"`
	TurnID          string          `json:"turnId"`
	Seq             int64           `json:"seq"`
	EventID         string          `json:"eventId"`
	Timestamp       int64           `json:"timestamp"`
	Kind            string          `json:"kind"`
	Payload         json.RawMessage `json:"payload"`
}

type officeAcePayload struct {
	Type       string         `json:"type"`
	Origin     string         `json:"origin"`
	Content    string         `json:"content"`
	ToolCallID string         `json:"toolCallId"`
	ToolName   string         `json:"toolName"`
	ToolInput  map[string]any `json:"toolInput"`
	Metadata   map[string]any `json:"metadata"`
	Status     string         `json:"status"`
}

type officeAceInner struct {
	Type          string `json:"type"`
	Text          string `json:"text"`
	MergeStrategy string `json:"mergeStrategy"`
}

type officeAceThreadMeta struct {
	ThreadID string `json:"threadId"`
}

type officeAceSQLRow struct {
	ThreadID       string `json:"threadId"`
	Title          string `json:"title"`
	ProjectPath    string `json:"projectPath"`
	CreatedAt      string `json:"createdAt"`
	LastActiveAt   string `json:"lastActiveAt"`
	PreferredModel string `json:"preferredModel"`
}

type officeAceThreadInfo struct {
	title, project, model string
	created, active       time.Time
}

type officeAceTurn struct {
	id       string
	started  time.Time
	user     string
	userTime time.Time
	text     strings.Builder
	thinking strings.Builder
	hasText  bool
	hasThink bool
	calls    []officeAceToolCall
	results  map[string]officeAceToolResult
	lastTime time.Time
}

type officeAceToolCall struct {
	id, name string
	time     time.Time
}

type officeAceToolResult struct {
	id, content string
	time        time.Time
}

// LoadOfficeAce is the cold load for the registry.
func LoadOfficeAce() []model.Session {
	return parseFiles(OfficeAceEventFiles(), ParseOfficeAceShard)
}

// ParseOfficeAceShard parses the whole session directory a shard belongs to.
// Shards of one thread share a sequence space and may overlap or arrive out of
// order, so a single shard is always folded into every other shard beside it.
func ParseOfficeAceShard(path string) ([]model.Session, error) {
	return parseOfficeAceDir(filepath.Dir(path))
}

func parseOfficeAceDir(dir string) ([]model.Session, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var shards []string
	for _, e := range entries {
		if !e.IsDir() && isOfficeAceShard(e.Name()) {
			shards = append(shards, filepath.Join(dir, e.Name()))
		}
	}
	sort.Slice(shards, func(i, j int) bool {
		loI, _ := officeAceShardSpan(filepath.Base(shards[i]))
		loJ, _ := officeAceShardSpan(filepath.Base(shards[j]))
		if loI != loJ {
			return loI < loJ
		}
		return shards[i] < shards[j]
	})
	var events []officeAceEnvelope
	for _, shard := range shards {
		raw, rerr := os.ReadFile(shard)
		if rerr != nil {
			continue
		}
		// A partially written shard is skipped as a whole: decoding fewer
		// events than the shard claims would hide a turn's tail.
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		var batch []officeAceEnvelope
		if json.Unmarshal(raw, &batch) != nil {
			continue
		}
		events = append(events, batch...)
	}
	if len(events) == 0 {
		return nil, nil
	}
	meta := officeAceReadMeta(dir)
	return []model.Session{officeAceBuildSession(dir, events, meta)}, nil
}

// officeAceReadMeta reads thread.json and the read-only SQLite thread hash,
// returning metadata for the thread named by thread.json. SQLite is a cache of
// titles and working directories: an unavailable CLI, locked WAL, or missing
// database must not cost the conversation its messages.
func officeAceReadMeta(dir string) officeAceThreadInfo {
	var info officeAceThreadInfo
	if threadID := officeAceThreadID(dir); threadID != "" && SQLite3Available() {
		db := officeAceDBForDir(dir)
		if _, err := os.Stat(db); err != nil {
			return info
		}
		// SQLite holds one oc_kv_hash row per thread field. Grouping in the query
		// keeps the result to one object per thread even when other threads exist.
		sql := "select json_object('threadId', key, " +
			"'title', max(case when field='title' then value end), " +
			"'projectPath', max(case when field='projectPath' then value end), " +
			"'createdAt', max(case when field='createdAt' then value end), " +
			"'lastActiveAt', max(case when field='lastActiveAt' then value end), " +
			"'preferredModel', max(case when field='preferredModel' then value end)) " +
			"from oc_kv_hash where key = 'office-claw:thread:" + officeAceSQLQuote(threadID) + "' " +
			"group by key;"
		out, err := sqliteOutput(db, sql)
		if err != nil {
			return info
		}
		rows, err := sqliteObjects[officeAceSQLRow](out)
		if err != nil || len(rows) == 0 {
			return info
		}
		r := rows[0]
		info.title = strings.TrimSpace(r.Title)
		info.project = strings.TrimSpace(r.ProjectPath)
		info.model = strings.TrimSpace(r.PreferredModel)
		if t := officeAceMillisString(r.CreatedAt); !t.IsZero() {
			info.created = t
		}
		if t := officeAceMillisString(r.LastActiveAt); t.After(info.active) {
			info.active = t
		}
	}
	return info
}

func officeAceThreadID(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, officeAceThreadFile))
	if err != nil {
		return ""
	}
	var tm officeAceThreadMeta
	if json.Unmarshal(raw, &tm) != nil {
		return ""
	}
	return strings.TrimSpace(tm.ThreadID)
}

func officeAceSQLQuote(s string) string { return strings.ReplaceAll(s, "'", "''") }

func officeAceMillis(v int64) time.Time {
	if v <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

func officeAceMillisString(s string) time.Time {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return officeAceMillis(v)
}

//nolint:gocognit,gocyclo // one branch per event kind of the on-disk protocol; splitting hides the turn state machine
func officeAceBuildSession(dir string, events []officeAceEnvelope, meta officeAceThreadInfo) model.Session {
	s := model.Session{
		Harness: "officeace",
		ID:      filepath.Base(dir),
		Path:    filepath.Join(dir, officeAceThreadFile),
		Title:   meta.title,
	}
	if meta.project != "" {
		s.Project = projectName(meta.project)
	} else {
		s.Project = "-"
	}
	if !meta.created.IsZero() {
		s.Started = meta.created
	}
	if !meta.active.IsZero() {
		s.Updated = meta.active
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].Seq < events[j].Seq })

	turns := make(map[string]*officeAceTurn)
	var order []string
	getTurn := func(id string) *officeAceTurn {
		if id == "" {
			id = "turn-unknown"
		}
		t, ok := turns[id]
		if !ok {
			t = &officeAceTurn{id: id, results: map[string]officeAceToolResult{}}
			turns[id] = t
			order = append(order, id)
		}
		return t
	}
	seenSeq := map[string]bool{}
	for _, ev := range events {
		if ev.Seq > 0 {
			key := strconv.FormatInt(ev.Seq, 10) + "|" + ev.EventID
			if seenSeq[key] {
				continue
			}
			seenSeq[key] = true
		}
		if ev.Payload == nil {
			ev.Payload = json.RawMessage("{}")
		}
		ts := officeAceMillis(ev.Timestamp)
		t := getTurn(ev.TurnID)
		if !ts.IsZero() {
			t.lastTime = ts
		}
		if ev.Kind == "turn.started" {
			var p officeAcePayload
			if json.Unmarshal(ev.Payload, &p) == nil {
				if p.Content != "" {
					t.user = capParsedMessage(p.Content)
					t.userTime = ts
				}
			}
			if !ts.IsZero() && t.started.IsZero() {
				t.started = ts
			}
			continue
		}
		if ev.Kind != "agent.message" {
			continue
		}
		var p officeAcePayload
		if json.Unmarshal(ev.Payload, &p) != nil {
			continue
		}
		if p.Metadata != nil && s.Model == nil {
			if id := str(p.Metadata["model"]); id != "" {
				s.SetModel(str(p.Metadata["provider"]), id)
			}
		}
		switch p.Type {
		case "text":
			if p.Content != "" {
				t.text.WriteString(p.Content)
				t.hasText = true
			}
		case "tool_use":
			if p.ToolCallID != "" {
				t.calls = append(t.calls, officeAceToolCall{id: p.ToolCallID, name: p.ToolName, time: ts})
			}
		case "tool_result":
			if p.ToolCallID != "" {
				t.results[p.ToolCallID] = officeAceToolResult{id: p.ToolCallID, content: p.Content, time: ts}
			}
		case "system_info":
			var inner officeAceInner
			if json.Unmarshal([]byte(p.Content), &inner) == nil {
				if inner.Type == "thinking" && (inner.MergeStrategy == "" || inner.MergeStrategy == "append") {
					if inner.Text != "" {
						t.thinking.WriteString(inner.Text)
						t.hasThink = true
					}
				}
			}
		case "done":
			if usage, ok := p.Metadata["usage"].(map[string]any); ok {
				applyUsageMap(&s, usage)
			}
		}
	}
	if s.Model == nil && meta.model != "" {
		s.SetModel("", meta.model)
	}
	for _, id := range order {
		t := turns[id]
		stamp := t.started
		if stamp.IsZero() {
			stamp = t.lastTime
		}
		if stamp.IsZero() {
			stamp = s.Started
		}
		userTime := t.userTime
		if userTime.IsZero() {
			userTime = stamp
		}
		if t.user != "" {
			s.Messages = append(s.Messages, model.Message{Role: model.RoleUser, Text: t.user, Time: userTime})
		}
		assistantTime := t.lastTime
		if assistantTime.IsZero() || assistantTime.Before(userTime) {
			assistantTime = userTime
		}
		if t.hasThink {
			s.Messages = append(s.Messages, model.Message{Role: model.RoleAssistant, Text: capParsedMessage(t.thinking.String()), Time: assistantTime})
		}
		if t.hasText {
			s.Messages = append(s.Messages, model.Message{Role: model.RoleAssistant, Text: capParsedMessage(t.text.String()), Time: assistantTime})
		}
		for _, call := range t.calls {
			res, ok := t.results[call.id]
			if !ok {
				continue
			}
			s.AddToolCall(call.name, false)
			if res.content != "" {
				rt := res.time
				if rt.IsZero() {
					rt = assistantTime
				}
				s.Messages = append(s.Messages, model.Message{Role: model.RoleToolOutput, Text: capParsedMessage(res.content), Time: rt})
			}
		}
		s.Touch(stamp)
		s.Touch(assistantTime)
		for _, call := range t.calls {
			if res, ok := t.results[call.id]; ok && !res.time.IsZero() {
				s.Touch(res.time)
			}
		}
	}
	if s.Started.IsZero() {
		if fi, err := os.Stat(filepath.Join(dir, officeAceThreadFile)); err == nil {
			s.Started = fi.ModTime()
		} else if fi, err := os.Stat(dir); err == nil {
			s.Started = fi.ModTime()
		}
	}
	if s.Updated.IsZero() {
		s.Updated = s.Started
	}
	if s.Title == "" {
		// A thread without title metadata still gets one: the opening user
		// question, or the assistant's first line when no user turn exists.
		for _, m := range s.Messages {
			if m.Role == model.RoleUser || m.Role == model.RoleAssistant {
				if title := firstTitleLine(m.Text); title != "" {
					s.Title = title
					s.AgentTitle = m.Role == model.RoleAssistant
					break
				}
			}
		}
	}
	return s
}

func firstTitleLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}
