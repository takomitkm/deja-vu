package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// Qwen Work 2.9.x moved its conversations out of ~/.qwenworkcn into an
// Electron app-data SQLite store: %APPDATA%\QwenWorkCN\data\agents.db (and
// %APPDATA%\QwenWork\data\agents.db for the global edition). Three tables hold
// a session: chats (the UI conversation), sub_chats (one agent run, carrying
// the SDK session uuid that names the gen1 JSONL file) and messages, whose
// "parts" column is an AI SDK v5 UIMessage part array:
//
//	text, data-image, artifact, and tool-<Name> parts carrying
//	{toolCallId, toolName, input, output, result, state}; state is
//	'output-available' or 'output-error', and tool-Thinking holds model
//	reasoning in input.text rather than a real tool call.
//
// The flash-cli qwenwork.db the 2.9.1 port read is the engine mirror of the
// same conversations, with a host context envelope wrapped into its prompt
// texts. All three generations stay readable (qwenwork.go loads them side by
// side); on this machine qwenwork.db's nine ses_ ids do not equal any agents.db
// id, but its nine session directories match nine of the sixteen app-data
// worktree paths, so the index keeps both keys where ids do not meet and
// prefers agents.db whenever they do. The store's clocks are unix SECONDS,
// unlike qwenwork.db's milliseconds.
//
// DEJA_QWENWORK_APPDATA replaces the app-data base the store is looked up in.
const qwenWorkAgentsName = "agents.db"

// qwenWorkAppNames are the two product editions that ship the agents store.
var qwenWorkAppNames = []string{"QwenWorkCN", "QwenWork"}

// QwenWorkAppDataDirs lists the <base>/<edition>/data directories where Qwen
// Work keeps its stores, CN first: %APPDATA% on windows, Library/Application
// Support on darwin, the XDG config home elsewhere. DEJA_QWENWORK_APPDATA
// replaces the base outright.
func QwenWorkAppDataDirs() []string {
	if base := strings.TrimSpace(os.Getenv("DEJA_QWENWORK_APPDATA")); base != "" {
		return qwenWorkJoinData(filepath.Clean(base))
	}
	home := Home()
	switch runtime.GOOS {
	case "windows":
		app := os.Getenv("APPDATA")
		if app == "" {
			app = filepath.Join(home, "AppData", "Roaming")
		}
		return qwenWorkJoinData(app)
	case "darwin":
		return qwenWorkJoinData(filepath.Join(home, "Library", "Application Support"))
	default:
		cfg := ospaths.XDGConfigHome()
		if cfg == "" {
			cfg = filepath.Join(home, ".config")
		}
		return qwenWorkJoinData(cfg)
	}
}

// qwenWorkJoinData is <base>/<edition>/data for each Qwen Work edition.
func qwenWorkJoinData(base string) []string {
	if base == "" {
		return nil
	}
	var out []string
	for _, app := range qwenWorkAppNames {
		out = append(out, filepath.Join(base, app, "data"))
	}
	return out
}

// QwenWorkAgentsDBs are the agents.db stores that exist and are non-empty. The
// sqlite3 CLI creates a missing database on open, so an absent path must never
// reach the readers. The store name matches ignoring case (qwenWorkFindCaseFolded
// falls back to a listing only when the exact spelling is absent), and the
// returned path is the one on disk.
func QwenWorkAgentsDBs() []string {
	var out []string
	for _, dir := range QwenWorkAppDataDirs() {
		p := qwenWorkFindCaseFolded(dir, qwenWorkAgentsName)
		if p == "" {
			continue
		}
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
			out = append(out, p)
		}
	}
	return dedupQwenWorkPaths(out)
}

// QwenWorkAgentsMatch reports whether p is a Qwen Work agents.db: the file has
// to sit directly in one of the two app-data directories. Another harness's or
// an unrelated agents.db elsewhere stays unclaimed, and the match never probes
// tables — the registry claims stores by path, like every other kind. The base
// name matches ignoring ASCII case, like QwenWorkDBMatch: a walk hands back the
// file's real spelling, and an importer's Agents.db must still be claimed.
func QwenWorkAgentsMatch(p string) bool {
	if p == "" || !strings.EqualFold(filepath.Base(p), qwenWorkAgentsName) {
		return false
	}
	clean := filepath.Clean(filepath.Dir(filepath.Clean(p)))
	for _, dir := range QwenWorkAppDataDirs() {
		d := filepath.Clean(dir)
		if clean == d || (runtime.GOOS == "windows" && strings.EqualFold(clean, d)) {
			return true
		}
	}
	return false
}

// ParseQwenWorkAgentsDB reads every conversation in a Qwen Work agents.db.
func ParseQwenWorkAgentsDB(path string) ([]model.Session, error) {
	return parseQwenWorkAgentsDB(path, time.Time{})
}

// ParseQwenWorkAgentsDBSince reads the agents.db sessions changed after t.
// Sessions come back whole: an index pass replaces what it holds for a session
// it re-read, so a since read that returned one turn would drop the rest
// (#2075, the shape hermes and goose describe).
func ParseQwenWorkAgentsDBSince(path string, t time.Time) ([]model.Session, error) {
	return parseQwenWorkAgentsDB(path, t)
}

// ParseQwenWorkAgentsNewest reads the most recently updated conversation of a
// Qwen Work agents.db that actually holds prose, for doctor's health probe.
// Like ParseQwenWorkNewest it narrows the read in SQL to one chat — the bounded
// probe opencode's doctor row uses — instead of streaming a store that can be
// gigabytes to answer one yes/no question, and walks a few recent candidates
// because the newest chat can parse to nothing (#4151).
func ParseQwenWorkAgentsNewest(path string) ([]model.Session, error) {
	if !SQLite3Available() {
		return nil, nil
	}
	candQ := `select c2.id from chats c2` +
		` where c2.deleted_at is null and c2.archived_at is null` +
		` and exists (select 1 from messages m2 where m2.chat_id = c2.id and m2.role in ('user','assistant'))` +
		` order by max(coalesce(c2.updated_at, 0), coalesce(c2.created_at, 0)) desc, c2.id desc` +
		` limit ` + strconv.Itoa(qwenWorkProbeCandidates)
	out, err := sqliteOutput(path, candQ)
	if err != nil {
		return nil, err
	}
	for _, id := range sqliteLines(out) {
		ss, err := parseQwenWorkAgentsDBWhere(path, time.Time{}, " and c.id='"+sqlEscape(id)+"'")
		if err != nil {
			return nil, err
		}
		if len(ss) > 0 {
			return ss, nil
		}
	}
	return nil, nil
}

func parseQwenWorkAgentsDB(db string, since time.Time) ([]model.Session, error) {
	return parseQwenWorkAgentsDBWhere(db, since, "")
}

// parseQwenWorkAgentsDBWhere reads the agents.db rows, optionally narrowed by
// a SQL fragment appended to the chats filter (the doctor probe uses it to
// bound the read to the newest conversation). Rows stream one at a time —
// sqliteRows, as hermes, goose and zenflow read their stores — because the
// parts column holds whole AI SDK message payloads: buffering the join's
// answer for a long-running store grew peak memory with the history rather
// than the working set, and one giant tool-output part was enough to make an
// index run OOM instead of report the store.
func parseQwenWorkAgentsDBWhere(db string, since time.Time, extra string) ([]model.Session, error) {
	if !SQLite3Available() {
		return nil, nil
	}
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		// A missing or empty store holds no sessions. nilerr does not report
		// this compound form, so the old //nolint:nilerr is gone (nolintlint).
		return nil, nil
	}
	// chats left-joined to messages: a chat with no rows of its own is still
	// seen, and dropped with it. Deleted and archived conversations are Qwen
	// Work's own tombstones (deleted_at/archived_at stamped), not history to
	// recall. Messages arrive in the app's order: sequence is unique per
	// sub-chat, so it leads the second-resolution clock.
	//
	// sub_chats is not joined here — a chat with two of them would multiply
	// every message row — the identity lookup below reads it separately.
	//
	// json_object rather than the shell's -json mode, which is quadratic in
	// what it escapes — see sqliteRows.
	q := `select json_object(
		'cid', c.id, 'cname', coalesce(c.name, ''), 'wt', coalesce(c.worktree_path, ''),
		'created', coalesce(c.created_at, 0), 'updated', coalesce(c.updated_at, 0),
		'mid', m.id, 'role', coalesce(m.role, ''), 'parts', coalesce(m.parts, '[]'),
		'meta', coalesce(m.metadata, '{}'), 'msgtime', coalesce(m.created_at, 0)
	) from chats c left join messages m on m.chat_id = c.id
	where c.deleted_at is null and c.archived_at is null` + extra + `
	order by c.id, m.sequence, m.created_at, m.id;`
	cmd, stopRead := sqliteReadCmd(db, q)
	defer stopRead()
	dec, err := sqliteRows(cmd)
	if err != nil {
		return nil, err
	}
	fold := newQwenWorkAgentsFold(db)
	rows := 0
	for dec.More() {
		var r qwenWorkAgentsRow
		if err := sqliteDecodeRow(dec, &r); err != nil {
			return nil, sqliteRowError(cmd, err)
		}
		rows++
		fold.add(r)
	}
	if err := cmd.Wait(); err != nil {
		if rows == 0 {
			// A store whose tables the query could not name fails here rather
			// than reading as empty, the way every db-backed reader does
			// (#5517).
			return nil, schemaChanged("agents.db", err)
		}
		return nil, err
	}
	sessions := fold.finish()
	if since.IsZero() {
		return sessions, nil
	}
	// The watermark's own second goes back a whole second: the columns hold
	// unix seconds, so a turn written in the same second the last pass saw
	// compares equal to the watermark and a strict > would leave it out for
	// good (the guard hermes spells in ParseHermesDBSince, #2075).
	floor := since.Add(-time.Second)
	var kept []model.Session
	for _, s := range sessions {
		if s.Updated.After(floor) {
			kept = append(kept, s)
		}
	}
	return kept, nil
}

type qwenWorkAgentsRow struct {
	CID     string `json:"cid"`
	CName   string `json:"cname"`
	WT      string `json:"wt"`
	Created int64  `json:"created"`
	Updated int64  `json:"updated"`
	MID     string `json:"mid"`
	Role    string `json:"role"`
	Parts   string `json:"parts"`
	Meta    string `json:"meta"`
	MsgTime int64  `json:"msgtime"`
}

// qwenWorkPart is one AI SDK v5 UIMessage part. Only the fields deja reads are
// decoded: text carries the words, a tool-<name> part its toolName and state;
// data-image, artifact and unknown types stay silent (no searchable text, and
// no tool count — an artifact is the product of a call, not another call).
type qwenWorkPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ToolName string `json:"toolName"`
	State    string `json:"state"`
}

// qwenWorkAgentsFold accumulates the streamed chat/message rows into
// sessions. The rows arrive in (chat, sequence) order, so each new chat id
// opens the next session; the sub-chat identity is applied at the end, once
// every row has been read and the side lookup can run against a store nobody
// else's sqlite3 child is holding open mid-stream.
type qwenWorkAgentsFold struct {
	db        string
	at        map[string]int
	sessions  []model.Session
	seenParts map[string]bool
}

func newQwenWorkAgentsFold(db string) *qwenWorkAgentsFold {
	return &qwenWorkAgentsFold{db: db, at: map[string]int{}, seenParts: map[string]bool{}}
}

func (f *qwenWorkAgentsFold) add(r qwenWorkAgentsRow) {
	if r.CID == "" {
		return
	}
	i, ok := f.at[r.CID]
	if !ok {
		i = len(f.sessions)
		f.at[r.CID] = i
		// worktree_path is Qwen Work's internal task workspace under
		// .qwenworkcn for ordinary app chats — never the person's project
		// — so it goes through the same rule the JSONL reader uses and
		// falls back to the unnamed project.
		project := qwenWorkProjectFromDir(r.WT)
		if project == "" {
			project = "-"
		}
		f.sessions = append(f.sessions, model.Session{
			Harness:        "qwenwork",
			ID:             r.CID,
			Project:        project,
			ProjectFromDir: project == "-",
			Path:           f.db,
			Title:          r.CName,
			Started:        qwenWorkSeconds(r.Created),
			Updated:        qwenWorkSeconds(r.Updated),
		})
	}
	s := &f.sessions[i]
	if r.MID == "" {
		return
	}
	if r.Role != "user" && r.Role != "assistant" {
		return
	}
	var parts []qwenWorkPart
	if json.Unmarshal([]byte(r.Parts), &parts) != nil {
		return
	}
	t := qwenWorkSeconds(r.MsgTime)
	if t.IsZero() {
		t = s.Started
	}
	s.Touch(t)
	// The message's spoken text is the non-injected `text` parts joined;
	// every tool-<name>, data-image and artifact part stays out of the
	// prose. The same part twice in one message (a stream that rewrote a
	// turn in place) is one record — the dedupe qwenwork_db.go keyed on
	// (message, text).
	var body string
	for _, p := range parts {
		if p.Type != "text" || strings.TrimSpace(p.Text) == "" {
			continue
		}
		if r.Role == "user" && qwenWorkInjectedText(p.Text) {
			continue
		}
		key := r.MID + "\x00" + r.Role + "\x00" + p.Text
		if f.seenParts[key] {
			continue
		}
		f.seenParts[key] = true
		if body != "" {
			body += "\n"
		}
		body += p.Text
	}
	if body != "" {
		s.Messages = append(s.Messages, model.Message{Role: r.Role, Text: body, Time: t})
	}
	if modelID := qwenWorkMetaModel(r.Meta); modelID != "" {
		// The last non-empty metadata.modelId wins: a model switch
		// mid-conversation is a fact of its final state.
		s.SetModel("", modelID)
	}
	for _, p := range parts {
		name, isTool := strings.CutPrefix(p.Type, "tool-")
		if !isTool || name == "" {
			continue
		}
		if name == "Thinking" {
			// tool-Thinking is the reasoning channel (input.text), not a
			// call the agent made; counting it would say the session ran
			// a tool once per thought.
			continue
		}
		tool := p.ToolName
		if tool == "" {
			tool = name
		}
		s.AddToolCall(tool, p.State == "output-error")
	}
}

// finish folds the streamed sessions into their final form: the sub-chat
// identity replaces a chat id where exactly one runtime names it, empty
// conversations drop, and the list orders by id.
func (f *qwenWorkAgentsFold) finish() []model.Session {
	// Session identity: sub_chats.session_id when the chat has exactly one
	// sub-chat carrying one — that uuid is what the gen1 JSONL file is named
	// after, so the two generations of one conversation share the key
	// qwenwork:<uuid> and the index's same-id collision handling merges them,
	// with the live store owning the row (internal/index qwenwork pair rule).
	// Otherwise the chat's own id stands in.
	runtimes := qwenWorkRuntimeIDs(f.db)
	for i := range f.sessions {
		if sid, one := runtimes[f.sessions[i].ID]; one {
			f.sessions[i].ID = sid
		}
	}
	kept := f.sessions[:0]
	for _, s := range f.sessions {
		if len(s.Messages) > 0 {
			kept = append(kept, s)
		}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].ID < kept[j].ID })
	return kept
}

// qwenWorkInjectedText reports a user-part text Qwen Work wrote rather than
// anyone typed: a <system…> envelope (the same prefix rule the JSONL reader
// uses), or nothing but "@[image:…]" placeholders — the message's substance is
// its data-image part, which deja does not index, so the bare placeholder
// would only add noise.
func qwenWorkInjectedText(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" || strings.HasPrefix(t, "<system") {
		return true
	}
	for strings.HasPrefix(t, "@[image:") {
		end := strings.IndexByte(t, ']')
		if end < 0 {
			return false
		}
		t = strings.TrimSpace(t[end+1:])
	}
	return t == ""
}

// qwenWorkMetaModel is a message's metadata.modelId, "" when it names nothing
// ("unknown" is the store's placeholder for an uncatalogued turn).
func qwenWorkMetaModel(meta string) string {
	var m struct {
		ModelID string `json:"modelId"`
	}
	if json.Unmarshal([]byte(meta), &m) != nil {
		return ""
	}
	if m.ModelID == "" || m.ModelID == "unknown" {
		return ""
	}
	return m.ModelID
}

// qwenWorkSeconds converts a unix-SECONDS stamp; the store's empty 0 is no
// time.
func qwenWorkSeconds(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0).UTC()
}

// qwenWorkRuntimeIDs maps a chat id to its sub-chat session_id, present only
// where the chat has exactly one sub-chat carrying one. A failed lookup says
// nothing: the chat row's own id is still a valid identity, so a store without
// the table or the column stays readable.
func qwenWorkRuntimeIDs(db string) map[string]string {
	out := map[string]string{}
	b, err := sqliteOutput(db,
		`select json_object('cid', chat_id, 'sid', coalesce(session_id, ''), 'n', count(*)) `+
			`from sub_chats group by chat_id, session_id;`)
	if err != nil {
		return out
	}
	type row struct {
		CID string `json:"cid"`
		SID string `json:"sid"`
		N   int64  `json:"n"`
	}
	rows, err := sqliteObjects[row](b)
	if err != nil {
		return out
	}
	ambiguous := map[string]bool{}
	for _, r := range rows {
		if r.CID == "" {
			continue
		}
		if r.SID == "" || r.N != 1 || ambiguous[r.CID] {
			ambiguous[r.CID] = true
			delete(out, r.CID)
			continue
		}
		if _, clash := out[r.CID]; clash {
			ambiguous[r.CID] = true
			delete(out, r.CID)
			continue
		}
		out[r.CID] = r.SID
	}
	return out
}
