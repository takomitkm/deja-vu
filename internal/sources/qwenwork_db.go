package sources

import (
	"encoding/json"
	"fmt"
	"sort"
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
func ParseQwenWorkDB(path string) ([]model.Session, error) {
	if !SQLite3Available() {
		return nil, nil
	}
	query := `select json_object(
		'sid', s.id, 'directory', coalesce(s.directory, ''), 'title', coalesce(s.title, ''),
		'model', coalesce(s.model, ''), 'created', coalesce(s.time_created, 0), 'updated', coalesce(s.time_updated, 0),
		'mid', m.id, 'mdata', coalesce(m.data, '{}'), 'pdata', coalesce(p.data, '{}')
	) from session s
	join message m on m.session_id = s.id
	left join part p on p.message_id = m.id
	order by s.id, m.time_created, m.id, p.id;`
	out, err := sqliteOutput(path, query)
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
	rows, err := sqliteObjects[row](out)
	if err != nil {
		return nil, fmt.Errorf("bad qwenwork db json: %w", err)
	}
	at := map[string]int{}
	seenParts := map[string]bool{}
	var sessions []model.Session
	for _, r := range rows {
		if r.SID == "" {
			continue
		}
		i, ok := at[r.SID]
		if !ok {
			i = len(sessions)
			at[r.SID] = i
			project := qwenWorkProjectFromDir(r.Directory)
			sessions = append(sessions, model.Session{
				Harness:        "qwenwork",
				ID:             r.SID,
				Project:        project,
				ProjectFromDir: project == "",
				Path:           path,
				Title:          qwenWorkDBTitle(r.Title),
				Started:        qwenWorkMillis(r.Created),
				Updated:        qwenWorkMillis(r.Updated),
			})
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
		if md.Model != "" {
			s.SetModel("", md.Model)
		}
		t := qwenWorkMillis(md.Time.Created)
		if t.IsZero() {
			t = s.Started
		}
		s.Touch(t)
		var pd struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if r.PData == "" || json.Unmarshal([]byte(r.PData), &pd) != nil {
			continue
		}
		if pd.Type != "text" || strings.TrimSpace(pd.Text) == "" {
			continue
		}
		key := r.MID + "\x00" + pd.Text
		if seenParts[key] {
			continue
		}
		seenParts[key] = true
		s.Messages = append(s.Messages, model.Message{Role: role, Text: pd.Text, Time: t})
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

// ParseQwenWorkNewest reads the most recently updated session from a Qwen
// Work SQLite store, for doctor's health probe.
func ParseQwenWorkNewest(path string) ([]model.Session, error) {
	ss, err := ParseQwenWorkDB(path)
	if len(ss) == 0 || err != nil {
		return ss, err
	}
	newest := ss[0]
	for _, s := range ss[1:] {
		if s.Updated.After(newest.Updated) {
			newest = s
		}
	}
	return []model.Session{newest}, nil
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
