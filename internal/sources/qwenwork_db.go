package sources

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// ParseQwenWorkDB reads the canonical SQLite store Qwen Work 2.9.1 writes to
// <root>/.harness/flash-cli/qwenwork/qwenwork.db (and the older v2 identity
// copy). The rows are an event-sourced OpenCode-shaped schema:
//
//	session(id, project_id, directory, title, model, time_created, ...)
//	message(id, session_id, time_created, data)  -- data.role, data.time
//	part(id, message_id, session_id, data)       -- data.type: text, reasoning, tool, ...
//
// A session's text lives in its parts, so parts are joined to messages by
// message_id and messages to sessions by session_id. Only text parts become
// searchable messages; reasoning, step markers and tool state are excluded,
// and tool arguments are not indexed as prose.
//
// Rows are streamed one at a time (sqliteRows), the way hermes, goose and
// zenflow read their stores: buffering the whole join answer made peak memory
// grow with whatever the largest store happened to hold, and one giant part
// blob was enough to make an index run OOM rather than report the store.
func ParseQwenWorkDB(path string) ([]model.Session, error) {
	return parseQwenWorkDBWhere(path, "")
}

func parseQwenWorkDBWhere(path, where string) ([]model.Session, error) {
	if !SQLite3Available() {
		return nil, nil
	}
	query := `select json_object(
		'sid', s.id, 'directory', coalesce(s.directory, ''), 'title', coalesce(s.title, ''),
		'model', coalesce(s.model, ''), 'created', coalesce(s.time_created, 0), 'updated', coalesce(s.time_updated, 0),
		'mid', m.id, 'mdata', coalesce(m.data, '{}'), 'pdata', coalesce(p.data, '{}')
	) from session s
	join message m on m.session_id = s.id
	left join part p on p.message_id = m.id` + where + `
	order by s.id, m.time_created, m.id, p.id;`
	cmd, stopRead := sqliteReadCmd(path, query)
	defer stopRead()
	dec, err := sqliteRows(cmd)
	if err != nil {
		return nil, err
	}
	type row struct {
		SID       string `json:"sid"`
		Directory string `json:"directory"`
		Title     string `json:"title"`
		Model     string `json:"model"`
		Created   int64  `json:"created"`
		Updated   int64  `json:"updated"`
		MID       string `json:"mid"`
		MData     string `json:"mdata"`
		PData     string `json:"pdata"`
	}
	at := map[string]int{}
	seenParts := map[string]bool{}
	seenTools := map[string]bool{}
	fallbackProvider := map[string]string{}
	sessionModel := map[string]bool{}
	var sessions []model.Session
	rows := 0
	for dec.More() {
		var r row
		if err := sqliteDecodeRow(dec, &r); err != nil {
			return nil, sqliteRowError(cmd, err)
		}
		rows++
		if r.SID == "" {
			continue
		}
		i, ok := at[r.SID]
		if !ok {
			i = len(sessions)
			at[r.SID] = i
			project := qwenWorkProjectFromDir(r.Directory)
			s := model.Session{
				Harness:        "qwenwork",
				ID:             r.SID,
				Project:        project,
				ProjectFromDir: project == "",
				Path:           path,
				Title:          qwenWorkDBTitle(r.Title),
				Started:        qwenWorkMillis(r.Created),
				Updated:        qwenWorkMillis(r.Updated),
			}
			// session.model carries the conversation's selected model as
			// {"id":"glm-5.3-flash","providerID":"zai"}; keep the provider so
			// the model is attributed to the product that served it. A store
			// that leaves the column empty falls back to the per-message
			// modelID below, the last non-empty one winning the way agents.db
			// reads metadata.modelId.
			provider, modelID := qwenWorkDBSessionModel(r.Model)
			if modelID != "" {
				s.SetModel(provider, modelID)
				sessionModel[r.SID] = true
			} else if provider != "" {
				fallbackProvider[r.SID] = provider
			}
			sessions = append(sessions, s)
		}
		s := &sessions[i]
		var md struct {
			Role  string `json:"role"`
			Model string `json:"modelID"`
			Time  struct {
				Created int64 `json:"created"`
			} `json:"time"`
		}
		if json.Unmarshal([]byte(r.MData), &md) != nil {
			continue
		}
		role := md.Role
		if role != "user" && role != "assistant" {
			continue
		}
		if md.Model != "" && !sessionModel[r.SID] {
			s.SetModel(fallbackProvider[r.SID], md.Model)
		}
		t := qwenWorkMillis(md.Time.Created)
		if t.IsZero() {
			t = s.Started
		}
		s.Touch(t)
		var pd struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Tool     string          `json:"tool"`
			ToolName string          `json:"toolName"`
			CallID   string          `json:"callID"`
			State    json.RawMessage `json:"state"`
		}
		if r.PData == "" || json.Unmarshal([]byte(r.PData), &pd) != nil {
			continue
		}
		switch pd.Type {
		case "text":
			if strings.TrimSpace(pd.Text) == "" {
				continue
			}
			key := r.MID + "\x00" + pd.Text
			if seenParts[key] {
				continue
			}
			seenParts[key] = true
			s.Messages = append(s.Messages, model.Message{Role: role, Text: pd.Text, Time: t})
		case "tool":
			// A tool part's input/output live under state and stay out of the
			// prose; only the call and whether it failed are counted.
			name := pd.ToolName
			if name == "" {
				name = pd.Tool
			}
			if name == "" || name == "Thinking" {
				continue
			}
			callID := pd.CallID
			if callID != "" {
				key := r.SID + "\x00" + callID
				if seenTools[key] {
					continue
				}
				seenTools[key] = true
			}
			s.AddToolCall(name, qwenWorkToolFailed(pd.State))
		}
	}
	if err := cmd.Wait(); err != nil {
		if rows == 0 {
			// No stdout at all is two different things: a store with nothing
			// to read, or one whose tables the query could not name. Only the
			// first may read as empty (#5517).
			return nil, schemaChanged("qwenwork.db", err)
		}
		return nil, err
	}
	kept := sessions[:0]
	for _, s := range sessions {
		if len(s.Messages) > 0 {
			kept = append(kept, s)
		}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].ID < kept[j].ID })
	return kept, nil
}

// ParseQwenWorkDBSince reads the qwenwork.db sessions updated after t. The
// store's clock is milliseconds, so the watermark's own millisecond goes back
// one millisecond before the comparison, and sessions come back whole so the
// index replaces what it held for a key instead of adding to it (#2075).
func ParseQwenWorkDBSince(path string, t time.Time) ([]model.Session, error) {
	ss, err := ParseQwenWorkDB(path)
	if err != nil || t.IsZero() {
		return ss, err
	}
	floor := t.Add(-time.Millisecond)
	kept := make([]model.Session, 0, len(ss))
	for _, s := range ss {
		if s.Updated.After(floor) {
			kept = append(kept, s)
		}
	}
	return kept, nil
}

// qwenWorkProbeCandidates is how many recent conversations doctor's newest
// probe walks before calling the store empty: the newest session can parse to
// nothing (an opened-and-closed chat, or one whose every part is a tool call),
// and answering that with the next newest is what keeps a healthy store from
// reporting parsed-zero — the trap ParseOpencodeNewest documents (#4151),
// walked a few deep rather than parsed whole.
const qwenWorkProbeCandidates = 3

// ParseQwenWorkNewest reads the most recently updated session of a Qwen Work
// SQLite store that actually holds prose, for doctor's health probe. The read
// is narrowed in SQL to one session — the bounded probe opencode's doctor row
// and ParseGooseNewest use — because doctor asks one question of a store, and
// parsing a multi-gigabyte mirror to answer it read the whole store on every
// `deja index` (#4272's shape).
func ParseQwenWorkNewest(path string) ([]model.Session, error) {
	if !SQLite3Available() {
		return nil, nil
	}
	// The newest sessions that hold a user/assistant message. json_valid
	// first: message.data is app-written text and a corrupt row must skip,
	// not fail the probe — AND short-circuits left to right.
	candQ := `select s2.id from session s2 where exists (select 1 from message m2` +
		` where m2.session_id = s2.id and json_valid(m2.data)` +
		` and json_extract(m2.data, '$.role') in ('user', 'assistant'))` +
		` order by max(coalesce(s2.time_updated, 0), coalesce(s2.time_created, 0)) desc, s2.id desc` +
		` limit ` + strconv.Itoa(qwenWorkProbeCandidates)
	out, err := sqliteOutput(path, candQ)
	if err != nil {
		return nil, err
	}
	for _, id := range sqliteLines(out) {
		ss, err := parseQwenWorkDBWhere(path, " where s.id='"+sqlEscape(id)+"'")
		if err != nil {
			return nil, err
		}
		if len(ss) > 0 {
			return ss, nil
		}
	}
	return nil, nil
}

// sqliteLines reads back a one-column sqlite3 answer as lines.
func sqliteLines(b []byte) []string {
	var out []string
	for ln := range strings.SplitSeq(strings.TrimSpace(string(b)), "\n") {
		if ln = strings.TrimSpace(ln); ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

// qwenWorkDBSessionModel reads the session table's model column, which stores
// {"id":"glm-5.3-flash","providerID":"zai"} (and, in older stores, a plain
// model string). Both parts may be empty.
func qwenWorkDBSessionModel(raw string) (provider, id string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return "", ""
	}
	var obj struct {
		ID         string `json:"id"`
		ModelID    string `json:"modelID"`
		ProviderID string `json:"providerID"`
		Provider   string `json:"provider"`
	}
	if json.Unmarshal([]byte(raw), &obj) == nil {
		id = obj.ID
		if id == "" {
			id = obj.ModelID
		}
		provider = obj.ProviderID
		if provider == "" {
			provider = obj.Provider
		}
		return provider, id
	}
	var s string
	if json.Unmarshal([]byte(raw), &s) == nil {
		return "", s
	}
	return "", ""
}

// qwenWorkToolFailed reports a failed tool part, whose state is either an
// OpenCode-shaped {"status":"error"} object or a bare status string.
func qwenWorkToolFailed(state json.RawMessage) bool {
	raw := strings.TrimSpace(string(state))
	if raw == "" || raw == "null" {
		return false
	}
	var status string
	if json.Unmarshal(state, &status) == nil {
		return qwenWorkToolErrorStatus(status)
	}
	var obj struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(state, &obj) == nil {
		return qwenWorkToolErrorStatus(obj.Status)
	}
	return false
}

func qwenWorkToolErrorStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "error", "failed", "output-error":
		return true
	}
	return false
}

// qwenWorkDBTitle ignores Qwen Work's placeholder "New session - <timestamp>"
// titles; they name the clock, not the conversation.
func qwenWorkDBTitle(title string) string {
	if strings.HasPrefix(title, "New session - ") {
		return ""
	}
	return title
}

func qwenWorkMillis(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
