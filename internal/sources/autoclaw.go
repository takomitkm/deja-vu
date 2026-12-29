package sources

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// AutoClaw (Zhipu zwork desktop, zwork 2.7.0) keeps conversations in a WAL
// SQLite store per account, under one Electron user-data directory per release
// channel:
//
//	%APPDATA%\AutoClaw\accounts\<64-hex-account>\runtime\runtime.sqlite
//	%APPDATA%\AutoClaw-official\accounts\<64-hex-account>\runtime\runtime.sqlite
//	%APPDATA%\AutoClaw-oversea-official\accounts\<64-hex-account>\runtime\runtime.sqlite
//	<userData>\runtime\runtime.sqlite                           (older layout)
//	$ZWORK_USER_DATA\...                                       (channel override)
//	~/Library/Application Support/<channel>/...                (macOS)
//	${XDG_CONFIG_HOME:-~/.config}/<channel>/...                (Linux)
//
// The three channels (AutoClaw, AutoClaw-official, AutoClaw-oversea-official)
// are the same product shipped under different names, so all three are
// scanned in that order. The account directory holds runtime.sqlite and
// traces/<sessionId>/transcript-<runId>.jsonl; only the database carries the
// neutral session entries that make up a conversation. DEJA_AUTOCLAW_ROOT
// (or ZWORK_USER_DATA when it is unset) replaces the list with that single
// root, so tests and relocated stores need no APPDATA.
//
// Tables read here:
//
//	work_sessions(session_id, created_at, updated_at, title, deleted_at, workspace_id, ...)
//	work_runs(run_id, session_id, status, text, accept_order, workspace_root, ...)
//	work_workspace_folders(workspace_id, folder_path, is_primary, ...)
//	neutral_session_entries(session_id, entry_id, parent_entry_id, session_seq,
//	                        run_id, entry_type, payload, committed_at)
//
// payload is {"schemaVersion":"neutral-session-entry-v2","producer":...,"data":...}.
// One assistant turn is materialised as several independent rows: a reasoning
// projection, an assistant row carrying the content blocks and toolCalls, and
// an answer projection when the turn ends the run. Their bodies repeat the
// assistant's content verbatim, so folding them keeps a single assistant
// message per turn while tool_call / tool_result rows are paired by toolCallId
// for call counts and failures.

// autoclawChannelDirs are the Electron user-data directory names of AutoClaw's
// release channels, in the order the app's bootstrap derives them and dci
// scans them (lib/convert/autoclaw.mjs AUTOCLAW_CHANNEL_DIRS).
var autoclawChannelDirs = []string{"AutoClaw", "AutoClaw-official", "AutoClaw-oversea-official"}

// AutoClawRoots returns the Electron user-data roots AutoClaw writes to: one
// root when DEJA_AUTOCLAW_ROOT or ZWORK_USER_DATA is set, otherwise the three
// channel directories under the platform's user-data base.
func AutoClawRoots() []string {
	if p := strings.TrimSpace(os.Getenv("DEJA_AUTOCLAW_ROOT")); p != "" {
		return []string{filepath.Clean(expandTilde(p))}
	}
	if p := strings.TrimSpace(os.Getenv("ZWORK_USER_DATA")); p != "" {
		return []string{filepath.Clean(expandTilde(p))}
	}
	return autoclawDefaultRoots(runtime.GOOS, Home(), os.Getenv("APPDATA"), ospaths.XDGConfigHome())
}

// autoclawDefaultRoots gives the channel roots under the platform user-data
// base: APPDATA (or <home>/AppData/Roaming) on Windows, <home>/Library/
// Application Support on macOS, and ${XDG_CONFIG_HOME:-~/.config} on Linux.
func autoclawDefaultRoots(goos, home, appdata, xdgConfig string) []string {
	var base string
	switch goos {
	case "windows":
		base = strings.TrimSpace(appdata)
		if base == "" && home != "" {
			base = filepath.Join(home, "AppData", "Roaming")
		}
	case "darwin":
		if home != "" {
			base = filepath.Join(home, "Library", "Application Support")
		}
	default:
		if strings.TrimSpace(xdgConfig) != "" {
			base = strings.TrimSpace(xdgConfig)
		} else if home != "" {
			base = filepath.Join(home, ".config")
		}
	}
	if base == "" {
		return nil
	}
	out := make([]string, 0, len(autoclawChannelDirs))
	for _, dir := range autoclawChannelDirs {
		out = append(out, filepath.Join(base, dir))
	}
	return out
}

// AutoClawDBs lists every AutoClaw runtime.sqlite across all roots, newest
// first (ties broken by path) so a doctor naming an account picks the one
// recently used. Both the account-sharded layout and the older single-store
// layout are covered under each root; a corrupted account is isolated by the
// reader, not by discovery.
//
// The accounts/ listing is bounded: AutoClaw writes one directory per logged-in
// account, so a real install holds a handful and the count is not a
// conversation-volume surface. It is capped anyway so a hand-planted or
// corrupted accounts/ directory with an unbounded number of entries cannot make
// discovery materialise the whole listing — the entries past the cap are simply
// not opened, and the newest-first sort applies to what was found within it.
// The bound reuses the number the repo already uses for "how many of a store's
// things one read will name" (opencodeSetCap and friends, autoclawMetaRowCap).
func AutoClawDBs() []string {
	roots := AutoClawRoots()
	if len(roots) == 0 {
		return nil
	}
	type candidate struct {
		db    string
		mtime time.Time
	}
	seen := map[string]bool{}
	var found []candidate
	for _, root := range roots {
		add := func(db string) {
			if seen[db] || !autoclawDBPath(db, root) {
				return
			}
			seen[db] = true
			fi, err := os.Stat(db)
			if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
				return
			}
			found = append(found, candidate{db, fi.ModTime()})
		}
		add(filepath.Join(root, "runtime", "runtime.sqlite"))
		for _, name := range autoclawAccountDirs(filepath.Join(root, "accounts")) {
			add(filepath.Join(root, "accounts", name, "runtime", "runtime.sqlite"))
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if !found[i].mtime.Equal(found[j].mtime) {
			return found[i].mtime.After(found[j].mtime)
		}
		return found[i].db < found[j].db
	})
	out := make([]string, len(found))
	for i, c := range found {
		out[i] = c.db
	}
	return out
}

// autoclawAccountDirs names the account-keyed directories under a root's
// accounts/, up to autoclawAccountCap of them.
//
// os.ReadDir materialises the whole listing first, so a directory planted with a
// huge number of entries would be fully read before anything could stop it; the
// file handle is read in batches here instead (the shape manifest_health.go's
// hasBucketFile uses) so only what the cap needs is ever held.
func autoclawAccountDirs(accounts string) []string {
	f, err := os.Open(accounts)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var out []string
	for len(out) < autoclawAccountCap {
		entries, readErr := f.ReadDir(64)
		for _, e := range entries {
			if e.IsDir() && autoclawAccountKey(e.Name()) {
				out = append(out, e.Name())
				if len(out) >= autoclawAccountCap {
					break
				}
			}
		}
		// A short batch with no error is still the end of the directory; an
		// error after some entries leaves those read rather than nothing.
		if len(entries) == 0 || readErr != nil {
			break
		}
	}
	return out
}

// autoclawDBPath reports whether p is a runtime.sqlite directly under the
// root/runtime or under root/accounts/<account>/runtime — never a sibling
// root with a shared prefix.
func autoclawDBPath(p, root string) bool {
	return autoclawDBPathFor(runtime.GOOS, p, root)
}

// autoclawDBPathFor answers autoclawDBPath for an explicit host OS, so the
// Windows comparison is testable from a POSIX runner — the shape
// underJoyClawStateFor uses (joyclaw.go).
//
// The shape checks run on slash-canonicalised strings rather than on the
// platform's filepath package, because that is what makes the answer
// platform-independent in the code paths that matter: on Windows both sides are
// folded with EqualFold, since the filesystem there is case-insensitive. The
// store's root comes from APPDATA and its account keys from a directory
// listing, and a relocated store or a hand-written DEJA_AUTOCLAW_ROOT may spell
// the same directory in another case (C:\Users\X\APPDATA\Roaming\AutoClaw, or an
// account key in upper case) — while the file name and the "runtime" directory
// beside these two checks already folded case with EqualFold. A byte-exact root
// compare was the one place that could reject the store's own parent and so
// leave an account AutoClaw wrote unread.
//
// POSIX keeps the compare exact: /AutoClaw and /autoclaw are two directories
// there, and folding would claim a sibling store.
func autoclawDBPathFor(goos, p, root string) bool {
	if root == "" {
		return false
	}
	canon := func(s string) string {
		if goos == "windows" {
			s = slashed(s)
		} else {
			s = filepath.ToSlash(s)
		}
		return path.Clean(s)
	}
	same := func(a, b string) bool {
		if goos == "windows" {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	clean, cleanRoot := canon(p), canon(root)
	if !strings.EqualFold(path.Base(clean), "runtime.sqlite") {
		return false
	}
	parent := path.Dir(clean)
	if !strings.EqualFold(path.Base(parent), "runtime") {
		return false
	}
	// path.Join, not a concatenation: a root spelled "/" or "C:\" cleans to a
	// trailing separator, and "//runtime" would not equal the "/runtime" the
	// path side yields.
	if same(parent, path.Join(cleanRoot, "runtime")) {
		return true
	}
	account := path.Base(path.Dir(parent))
	if account == "" || account == "." || account == ".." || !autoclawAccountKey(account) {
		return false
	}
	// The account lives directly under <root>/accounts/<key>/runtime.
	return same(path.Dir(path.Dir(parent)), path.Join(cleanRoot, "accounts"))
}

// autoclawAccountCap bounds how many account directories AutoClawDBs will open
// under one root's accounts/. AutoClaw writes one per logged-in account, so a
// real machine has a handful; the cap is a backstop against a planted or
// corrupted directory, not a limit anyone's history reaches. It reuses the
// number this repo uses elsewhere for how many of a store's things one listing
// reads (the *SetCap family, autoclawMetaRowCap). A variable so a test can drive
// the boundary without creating two thousand directories.
var autoclawAccountCap = 2000

// autoclawAccountKey reports whether name is the 64-hex account key AutoClaw
// uses under accounts/. Requiring it keeps a sibling directory with a similar
// prefix from claiming this store.
func autoclawAccountKey(name string) bool {
	if len(name) != 64 {
		return false
	}
	for i := range len(name) {
		c := name[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// IsAutoClawDB reports whether p is one of AutoClaw's runtime databases by
// its path shape under any configured root; the reader decides whether it can
// actually be opened.
func IsAutoClawDB(p string) bool {
	if p == "" {
		return false
	}
	for _, root := range AutoClawRoots() {
		if autoclawDBPath(p, root) {
			return true
		}
	}
	return false
}

// LoadAutoClaw reads every AutoClaw account store across all channel roots on
// this machine. Each store is handed to dbRead, like the other SQLite sources:
// while the sqlite3 CLI is missing or broken SkipReason names the harness, and
// the same store counted as unread every pass would make each pass exit 3 over
// a tool (#794).
func LoadAutoClaw() []model.Session {
	var all []model.Session //nolint:prealloc // each account store adds an unknown number of sessions
	for _, db := range AutoClawDBs() {
		ss, err := ParseAutoClawDB(db)
		all = append(all, dbRead(db, ss, err)...)
	}
	return all
}

// autoclawMetaRowCap bounds the work_sessions rows one read of a store takes.
//
// The metadata query was unbounded: it selected every live session, sqliteOutput
// buffered the whole answer, and the reader held one map entry per session — so a
// store's cost grew with its session count a second time, beside the entry stream.
// It is now clipped per title, capped in rows, and — for a bounded read that
// carries a where (the since and newest paths) — scoped to the sessions that read
// touches, so the newest probe pulls one conversation's metadata rather than the
// account's. The reader uses a metadata row for no session the entry stream skipped
// anyway: one with no entries parses to zero messages and is dropped, one under a
// soft-deleted row is excluded by autoclawLiveFilter.
//
// 2000 is the number this repository already uses for exactly this question — how
// many sessions one database read will name (opencodeSetCap, gooseSetCap,
// hermesSetCap, openclawSetCap). A variable so a test can drive the boundary
// without seeding two thousand sessions.
var autoclawMetaRowCap = 2000

// autoclawMetaTitleChars bounds one title out of the metadata query. The index
// truncates a title to 60 runes for every surface it prints, so the megabyte a
// store could hold in one title column buys nothing — and dragging a value across
// the pipe is what makes a store read slow, which is why opencode clips its text
// the same way (opencode.go substr). The row cap times this clip bounds the bytes
// the buffered metadata answer can reach.
const autoclawMetaTitleChars = 1024

// autoclawMetaQuery reads session metadata and the primary workspace folder,
// clipped and capped, with every optional column guarded so a schema drift cannot
// take the store down. workspace_root on work_runs is the more precise cwd when
// present.
//
// A full read (where == "") filters only on deleted_at and lets the row cap bound
// it: the entry stream reads every live session anyway, and pulling the whole
// session_id set from neutral_session_entries first would be a second scan of the
// larger table for nothing. A bounded read (since, newest) additionally restricts
// the set to the sessions its own entry filter names — riding the identical
// autoclawLiveFilter so the two agree — so the newest probe reads one session's
// metadata, not the account's.
//
// limit is cap+1 so the reader can tell "at most cap sessions" from "more, the tail
// is truncated" without a second query. The order is by rowid — insertion order for
// this table, so no sort — keeping the newest-created sessions, which is what a
// capped read should prefer to a store's first conversations.
func autoclawMetaQuery(where string) string {
	q := `select json_object('id',cast(s.session_id as text),` +
		`'title',substr(coalesce(cast(s.title as text),''),1,` + strconv.Itoa(autoclawMetaTitleChars) + `),` +
		`'created_at',coalesce(cast(s.created_at as text),''),` +
		`'updated_at',coalesce(cast(s.updated_at as text),''),` +
		`'folder',coalesce((select cast(w.folder_path as text) from work_workspace_folders w ` +
		`where w.workspace_id = s.workspace_id order by w.is_primary desc, w.folder_path limit 1),` +
		`coalesce((select cast(r.workspace_root as text) from work_runs r ` +
		`where r.session_id = s.session_id and r.workspace_root is not null and r.workspace_root <> '' ` +
		`order by r.accept_order limit 1),''))) ` +
		`from work_sessions s where s.deleted_at is null`
	if where != "" {
		q += ` and s.session_id in (select e.session_id from neutral_session_entries e` +
			` where ` + autoclawLiveFilter + ` and (` + where + `))`
	}
	return q + ` order by s.rowid desc limit ` + strconv.Itoa(autoclawMetaRowCap+1)
}

// noteAutoClawMetaTruncated records that a store's metadata read stopped at the row
// cap: the sessions past it still index their conversation (the entry stream is
// untouched), only their title and workspace folder are not read. Said through the
// per-store diagnostics, which index narrates as skipped records and doctor carries
// in --json, rather than left silent (#814, #4341).
func noteAutoClawMetaTruncated(db string) {
	diagUnusableRecord(db, "metadata", fmt.Sprintf(
		"more than %d sessions; metadata capped, titles for the oldest not read",
		autoclawMetaRowCap))
}

// ParseAutoClawDB reads sessions from one AutoClaw runtime.sqlite.
func ParseAutoClawDB(db string) ([]model.Session, error) {
	return parseAutoClawDBWhere(db, "")
}

// ParseAutoClawDBNewest reads only the session holding the newest committed
// entry, the way ParseGooseNewest and ParseCursorDBNewest answer the one question
// doctor asks of a store — does it parse — without dumping it. The full reader
// hands every payload row of every account over the pipe and JSON decodes it; on
// a store of a few thousand entries with full turn bodies that is seconds of an
// already-slow report (the same lesson opencode learned, where one probe of a
// multi-gigabyte store cost 6.5 of 8 seconds). Here the streamed payloads are one
// conversation's, and the metadata read carries its own row cap
// (autoclawMetaRowCap).
func ParseAutoClawDBNewest(db string) ([]model.Session, error) {
	return parseAutoClawDBWhere(db, autoclawNewestWhere)
}

// autoclawNewestWhere names the session of the newest committed entry so the
// probe reads one conversation instead of the whole account. It orders by
// rowid, not by committed_at: neutral_session_entries is append-only, so the
// highest rowid is the last entry AutoClaw committed, and picking it is an
// index seek (the shape goose and hermes take with "order by id desc limit 1").
// Ordering by the timestamp instead would sort the whole entry table by a
// strftime just to name one row — the full-store scan the probe exists to
// avoid.
//
// The deletion guard is spelled again inside the subquery because the entry
// stream's own autoclawLiveFilter drops a deleted session's rows only
// downstream: without it, the newest entry of a store whose last session was
// deleted would name that session, and doctor would read zero sessions from a
// store that parses fine.
const autoclawNewestWhere = `e.session_id = (select e2.session_id from neutral_session_entries e2` +
	` where not exists (select 1 from work_sessions ds2` +
	` where ds2.session_id = e2.session_id and ds2.deleted_at is not null)` +
	` order by e2.rowid desc limit 1)`

// autoclawLiveFilter excludes the entries of a soft-deleted session. AutoClaw
// marks a deletion on work_sessions rather than removing the row, and the entry
// stream keeps every turn it committed: the entry read has to carry the same
// `deleted_at is null` guard the metadata read uses, or a deleted conversation
// is indexed again. A session with no work_sessions row at all is not a
// deleted one and stays.
const autoclawLiveFilter = `not exists (select 1 from work_sessions ds` +
	` where ds.session_id = e.session_id and ds.deleted_at is not null)`

// ParseAutoClawDBSince reads whole sessions that gained an entry after t, or
// whose metadata moved after it. work_sessions.updated_at is a candidate too:
// a rename or a workspace change writes no entry row, and the since read
// replaces what the index holds for a session it hands back — so a session the
// cursor skips keeps the title it had before the rename for the life of the
// index, or until a cold rebuild.
func ParseAutoClawDBSince(db string, t time.Time) ([]model.Session, error) {
	if t.IsZero() {
		return ParseAutoClawDB(db)
	}
	return parseAutoClawDBWhere(db, autoclawSinceWhere(t))
}

// autoclawClock is the SQLite expression that puts one timestamp column on the
// UTC millisecond grid deja compares against. Written as a prefix so a query
// reads `autoclawClock + "committed_at)"`.
const autoclawClock = `strftime('%Y-%m-%dT%H:%M:%f',`

// autoclawSinceWhere filters committed_at and updated_at without comparing them
// as text. The column is JavaScript's Date.toISOString, which always carries a
// three-digit fraction ("…:00.000Z"), while a Go watermark formatted with
// RFC3339Nano strips its trailing zeros ("…:00Z"): '.' sorts below 'Z', so the
// same instant read as older, and a store that writes a non-UTC offset —
// "2026-12-02T19:04:00+08:00" for the minute a whole-second watermark ends at —
// sorts below a "Z" watermark it is newer than and never reaches the index
// again. This is the shape #2030 fixed for goose and #2150 for grok.
//
// strftime normalises both sides to "YYYY-MM-DDTHH:MM:SS.mmm" in UTC. The
// function truncates at the millisecond, so the second of backoff the cutoff
// takes — a whole second, the way crush, hermes and kiro look — is what keeps a
// sub-millisecond update inside the watermark's own millisecond from being
// dropped: it is still a full second above the cutoff.
//
// A stamp SQLite cannot read normalises to null, and those rows are kept rather
// than dropped: a store that writes epoch numbers ("1777629600") read as older
// than every watermark under a text comparison and lost its sessions to the
// incremental path entirely. An unreadable stamp is a reason to re-read a
// session, not to hide it.
func autoclawSinceWhere(t time.Time) string {
	cutoff := sqlEscape(t.Add(-time.Second).UTC().Format("2006-01-02T15:04:05.000"))
	entry := autoclawClock + `committed_at)`
	updated := autoclawClock + `updated_at)`
	return `(e.session_id in (select session_id from neutral_session_entries where` +
		` ` + entry + ` is null or ` + entry + ` > '` + cutoff + `')` +
		` or e.session_id in (select session_id from work_sessions where` +
		` ` + updated + ` is null or ` + updated + ` > '` + cutoff + `'))`
}

// autoclawEntryRow is one neutral session entry streamed from SQLite.
type autoclawEntryRow struct {
	SessionID string `json:"session_id"`
	EntryID   string `json:"entry_id"`
	Seq       int64  `json:"seq"`
	Type      string `json:"type"`
	Payload   string `json:"payload"`
	At        string `json:"at"`
}

// autoclawMetaRow is one work_sessions row joined with its primary folder.
type autoclawMetaRow struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	Folder    string `json:"folder"`
}

// autoclawToolCall is one call named by an assistant row's toolCalls array.
type autoclawToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// autoclawAssistantData is the canonical body of an assistant row.
type autoclawAssistantData struct {
	Content   json.RawMessage    `json:"content"`
	Text      string             `json:"text"`
	ToolCalls []autoclawToolCall `json:"toolCalls"`
	StartedAt string             `json:"startedAt"`
	Model     autoclawModel      `json:"model"`
}

// autoclawModel is the `model` object the request and assistant rows carry:
// AutoClaw names the model of a turn as {"model":{"model":"<id>"}}.
type autoclawModel struct {
	Model string `json:"model"`
}

// autoclawPayload is the neutral-session-entry-v2 envelope.
type autoclawPayload struct {
	Data json.RawMessage `json:"data"`
}

func parseAutoClawDBWhere(db, where string) ([]model.Session, error) {
	if fi, err := os.Stat(db); err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return nil, nil
	}
	if !autoclawDBHasSchema(db) {
		return nil, nil
	}

	meta := map[string]autoclawMetaRow{}
	metaOut, err := sqliteOutput(db, autoclawMetaQuery(where))
	if err != nil {
		return nil, schemaChanged("autoclaw", err)
	}
	metaRows, err := sqliteObjects[autoclawMetaRow](metaOut)
	if err != nil {
		return nil, fmt.Errorf("autoclaw: decode sessions: %w", err)
	}
	// The query asks for one row more than the cap, so reaching the cap means the
	// store holds still more live sessions whose metadata was not read. Their
	// conversations still index (the entry stream below is not capped); only their
	// titles and workspace folders are missing, which is a partial read to say so.
	if len(metaRows) > autoclawMetaRowCap {
		noteAutoClawMetaTruncated(db)
		metaRows = metaRows[:autoclawMetaRowCap]
	}
	for _, r := range metaRows {
		if r.ID != "" {
			meta[r.ID] = r
		}
	}

	q := `select json_object('session_id',cast(e.session_id as text),'entry_id',cast(e.entry_id as text),` +
		`'seq',coalesce(e.session_seq,0),'type',cast(e.entry_type as text),` +
		`'payload',cast(e.payload as text),'at',cast(e.committed_at as text)) ` +
		`from neutral_session_entries e where ` + autoclawLiveFilter
	if where != "" {
		q += ` and (` + where + `)`
	}
	q += ` order by e.session_id, e.session_seq, e.rowid`
	cmd, stopRead := sqliteReadCmd(db, q)
	defer stopRead()
	dec, err := sqliteRows(cmd)
	if err != nil {
		return nil, err
	}

	by := map[string]*model.Session{}
	var order []string
	calls := map[autoclawCallKey]autoclawToolCall{}
	// seenEntries is keyed by (session_id, entry_id): a replayed WAL version
	// or a duplicated rowid hands the same committed entry back, and applying
	// it twice would add a second message, a second compaction summary, or a
	// second ToolErrors charge for one failed call.
	seenEntries := map[autoclawEntryKey]bool{}
	rows := 0
	var decodeErr error
	for dec.More() {
		var r autoclawEntryRow
		if err := sqliteDecodeRow(dec, &r); err != nil {
			decodeErr = sqliteRowError(cmd, err)
			break
		}
		rows++
		if r.SessionID == "" || r.EntryID == "" {
			continue
		}
		key := autoclawEntryKey{r.SessionID, r.EntryID}
		if seenEntries[key] {
			continue
		}
		seenEntries[key] = true
		s := by[r.SessionID]
		if s == nil {
			m := meta[r.SessionID]
			started := parseTimeAny(m.CreatedAt)
			cwd := m.Folder
			s = &model.Session{
				ID:       r.SessionID,
				Harness:  "autoclaw",
				Path:     db,
				Title:    m.Title,
				Project:  projectName(cwd),
				Started:  started,
				Updated:  started,
				Messages: []model.Message{},
			}
			by[r.SessionID] = s
			order = append(order, r.SessionID)
		}
		at := parseTimeAny(r.At)
		if !at.IsZero() {
			if s.Started.IsZero() || at.Before(s.Started) {
				s.Started = at
			}
			if at.After(s.Updated) {
				s.Updated = at
			}
		}
		autoclawApplyEntry(s, calls, r, at)
	}
	if decodeErr != nil {
		return nil, decodeErr
	}
	if _, err := dec.Token(); err != nil && err != io.EOF {
		return nil, sqliteRowError(cmd, err)
	}
	if err := cmd.Wait(); err != nil {
		if rows == 0 {
			return nil, schemaChanged("autoclaw", err)
		}
		return nil, err
	}
	// Metadata can name a session with no entries, or carry clocks later than
	// the last committed entry (a run that stopped before committing).
	for id, m := range meta {
		s := by[id]
		if s == nil {
			created := parseTimeAny(m.CreatedAt)
			updated := parseTimeAny(m.UpdatedAt)
			if updated.IsZero() {
				updated = created
			}
			by[id] = &model.Session{
				ID:      id,
				Harness: "autoclaw",
				Path:    db,
				Title:   m.Title,
				Project: projectName(m.Folder),
				Started: created,
				Updated: updated,
			}
			order = append(order, id)
			continue
		}
		if t := parseTimeAny(m.CreatedAt); !t.IsZero() && (s.Started.IsZero() || t.Before(s.Started)) {
			s.Started = t
		}
		if t := parseTimeAny(m.UpdatedAt); t.After(s.Updated) {
			s.Updated = t
		}
	}
	sort.Strings(order)
	out := make([]model.Session, 0, len(order))
	for _, id := range order {
		s := by[id]
		if len(s.Messages) == 0 {
			continue
		}
		out = append(out, *s)
	}
	return out, nil
}

// autoclawDBHasSchema reports whether the store names both AutoClaw tables. A
// probe that cannot run answers true — the way devinDBHasTable answers — so a
// store sqlite3 refuses (a corrupt file, a locked one) reaches the metadata
// query below and its error is reported, rather than reading as an empty store.
func autoclawDBHasSchema(db string) bool {
	return autoclawDBTableMaybe(db, "neutral_session_entries") && autoclawDBTableMaybe(db, "work_sessions")
}

func autoclawDBTableMaybe(db, table string) bool {
	out, err := sqliteOutput(db, `select count(*) from sqlite_master where type='table' and name='`+table+`'`)
	return err != nil || strings.TrimSpace(string(out)) != "0"
}

// autoclawCallKey identifies a tool call within one session.
type autoclawCallKey struct{ session, id string }

// autoclawSetModel records the model a request or assistant row names. Rows
// arrive in session_seq order, so a later non-empty model replaces an earlier
// one and the last one the session ran wins; a row with no model object leaves
// what the previous row recorded.
func autoclawSetModel(s *model.Session, m autoclawModel) {
	if id := strings.TrimSpace(m.Model); id != "" {
		s.SetModel("", id)
	}
}

// autoclawEntryKey is the idempotency key of one neutral entry: the entry id
// is only unique inside its session, so the pair is what identifies a row.
type autoclawEntryKey struct{ session, entry string }

// autoclawApplyEntry turns one neutral entry into messages and work records.
// reasoning, answer and tool_call rows are projections of the assistant row
// that declared them: their bodies are folded into that assistant message
// rather than emitted as duplicate turns.
func autoclawApplyEntry(s *model.Session, calls map[autoclawCallKey]autoclawToolCall, r autoclawEntryRow, at time.Time) {
	var payload autoclawPayload
	if json.Unmarshal([]byte(r.Payload), &payload) != nil {
		return
	}
	switch r.Type {
	case "request":
		var d struct {
			Text            string        `json:"text"`
			EffectivePrompt string        `json:"effectivePrompt"`
			Model           autoclawModel `json:"model"`
		}
		if json.Unmarshal(payload.Data, &d) != nil {
			return
		}
		autoclawSetModel(s, d.Model)
		text := strings.TrimSpace(d.Text)
		if text == "" {
			text = strings.TrimSpace(d.EffectivePrompt)
		}
		if text != "" {
			s.Messages = append(s.Messages, model.Message{Role: "user", Text: text, Time: at})
		}
	case "assistant":
		var d autoclawAssistantData
		if json.Unmarshal(payload.Data, &d) != nil {
			return
		}
		autoclawSetModel(s, d.Model)
		// The assistant row is the canonical owner of reasoning, text, and
		// tool calls. The entry id dedupe in the row loop keeps a duplicate
		// rowid or replayed WAL version from emitting a second message.
		text := autoclawAssistantText(d)
		if text != "" {
			s.Messages = append(s.Messages, model.Message{Role: "assistant", Text: text, Time: at})
		}
		if reasoning := autoclawAssistantReasoning(d.Content); reasoning != "" {
			s.AddTokens(0, 0, int64(len([]rune(reasoning))/4), 0)
		}
		for _, tc := range d.ToolCalls {
			if tc.ID == "" && tc.Name == "" {
				continue
			}
			calls[autoclawCallKey{s.ID, tc.ID}] = tc
			s.AddToolCall(tc.Name, false)
			if cmd := autoclawShellCommand(tc); cmd != "" {
				s.Messages = append(s.Messages, model.Message{Role: model.RoleCommand, Text: cmd, Time: at})
			}
		}
	case "tool_call":
		// Projections are keyed by the "<run>:model:<step>:attempt:<n>:assistant"
		// entry id that declared them; the tool_call row's own id ends in
		// ":tool_call:<callId>". A row with no matching assistant still keeps
		// a call for tool_errors accounting.
		var d struct {
			ToolCallID string          `json:"toolCallId"`
			ToolName   string          `json:"toolName"`
			Input      json.RawMessage `json:"input"`
		}
		if json.Unmarshal(payload.Data, &d) != nil || d.ToolCallID == "" {
			return
		}
		// A tool_call projection repeats a call already declared by the
		// assistant row; only a call without an assistant row is new.
		if _, ok := calls[autoclawCallKey{s.ID, d.ToolCallID}]; ok {
			return
		}
		tc := autoclawToolCall{ID: d.ToolCallID, Name: d.ToolName, Input: d.Input}
		calls[autoclawCallKey{s.ID, d.ToolCallID}] = tc
		s.AddToolCall(tc.Name, false)
		if cmd := autoclawShellCommand(tc); cmd != "" {
			s.Messages = append(s.Messages, model.Message{Role: model.RoleCommand, Text: cmd, Time: at})
		}
	case "tool_result":
		var d struct {
			ToolCallID string `json:"toolCallId"`
			Status     string `json:"status"`
			Error      struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(payload.Data, &d) != nil {
			return
		}
		failed := strings.EqualFold(d.Status, "error") || d.Error.Code != "" || d.Error.Message != ""
		// Calls were counted when the assistant row or a lone tool_call row
		// declared them; a result only adds its failure, so pairing does not
		// double the call tally.
		if failed {
			s.ToolErrors++
		}
	case "reasoning", "answer":
		// Projections of the assistant row above: their bodies repeat its
		// content verbatim and are folded into the single assistant message.
	case "compaction":
		var d struct {
			Summary string `json:"summary"`
		}
		if json.Unmarshal(payload.Data, &d) != nil {
			return
		}
		if text := strings.TrimSpace(d.Summary); text != "" {
			s.Messages = append(s.Messages, model.Message{Role: model.RoleSummary, Text: text, Time: at})
		}
	}
	// reasoning, answer, attachment and resource rows carry projections or
	// prompt context, not new conversational turns.
}

// autoclawAssistantText pulls the text blocks out of an assistant content
// array, or uses data.text when the row carries a plain string.
func autoclawAssistantText(d autoclawAssistantData) string {
	var plain string
	if json.Unmarshal(d.Content, &plain) == nil {
		plain = strings.TrimSpace(plain)
		if plain != "" {
			return plain
		}
	} else {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(d.Content, &blocks) == nil {
			var b strings.Builder
			for _, blk := range blocks {
				if blk.Type != "text" || blk.Text == "" {
					continue
				}
				if b.Len() > 0 {
					b.WriteString("\n")
				}
				b.WriteString(blk.Text)
			}
			if text := strings.TrimSpace(b.String()); text != "" {
				return text
			}
		}
	}
	return strings.TrimSpace(d.Text)
}

// autoclawAssistantReasoning returns the reasoning blocks of an assistant row,
// so thinking effort is retained after the reasoning projection is folded away.
func autoclawAssistantReasoning(raw json.RawMessage) string {
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, blk := range blocks {
		if blk.Type == "reasoning" && blk.Text != "" {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

// autoclawShellCommand records the command line of an `exec` tool call as a
// command work record, the way other harnesses with shell tools do.
func autoclawShellCommand(tc autoclawToolCall) string {
	if tc.Name != "exec" {
		return ""
	}
	var in map[string]any
	if json.Unmarshal(tc.Input, &in) != nil {
		return ""
	}
	cmd, _ := in["command"].(string)
	return strings.TrimSpace(cmd)
}
