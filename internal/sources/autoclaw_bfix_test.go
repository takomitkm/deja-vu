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

// autoclawSeed builds a fresh synthetic fixture and runs extra SQL against it.
// Every byte is invented for these tests; no real account data appears here.
func autoclawSeed(t *testing.T, sql string) string {
	t.Helper()
	db := autoclawFixture(t)
	if sql == "" {
		return db
	}
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("seed autoclaw fixture: %v: %s", err, out)
	}
	return db
}

func autoclawHasSession(ss []model.Session, id string) bool {
	for _, s := range ss {
		if s.ID == id {
			return true
		}
	}
	return false
}

func autoclawIDs(ss []model.Session) string {
	ids := make([]string, 0, len(ss))
	for _, s := range ss {
		ids = append(ids, s.ID)
	}
	return strings.Join(ids, ",")
}

func autoclawMessagesOf(ss []model.Session, id, text string) int {
	n := 0
	for _, s := range ss {
		if s.ID != id {
			continue
		}
		for _, m := range s.Messages {
			if m.Text == text {
				n++
			}
		}
	}
	return n
}

// B2 — the since filter compared committed_at / updated_at as raw text against a
// Go-formatted watermark, so whenever the two sides are spelled differently the
// dictionary order is not the time order. AutoClaw writes JavaScript's
// Date.toISOString ("…:00.000Z"); a Go RFC3339Nano watermark strips trailing zeros
// ("…:00Z"); and a store may carry a non-UTC offset. '.' sorts below 'Z' and a
// "+08:00"/"-06:00" hour sorts wrong against a "Z" hour, so a session genuinely
// newer than the watermark is left out of every incremental pass for the life of
// the index. The fix normalises both sides through SQLite's strftime — the shape
// goose (#2030) and grok (#2150) already carry. (julianday was rejected: its float
// day-number cannot hold sub-millisecond instants, which is the precision these
// stores actually write; strftime keeps millisecond resolution exactly.)
//
// Watermark 2026-12-01T10:00:01Z → the filter's cutoff is one second back,
// 10:00:00.000Z. Each session is decided by its OWN clocks with updated_at pinned
// below the cutoff, so only committed_at can bring it back — isolating the format
// question from the metadata clock.
func TestAutoClawSinceHandlesMixedTimestampFormats(t *testing.T) {
	const turn = "synthetic mixed-format turn"
	sql := `insert into work_sessions values
	  ('sess-offset','2026-12-01T09:00:00.000Z','2026-12-01T09:00:05.000Z','Synthetic offset','',null,'o','w1'),
	  ('sess-fraction','2026-12-01T09:00:00.000Z','2026-12-01T09:00:05.000Z','Synthetic fraction','',null,'o','w1'),
	  ('sess-stale','2026-12-01T09:00:00.000Z','2026-12-01T09:00:05.000Z','Synthetic stale','',null,'o','w1');
	insert into neutral_session_entries values
	  ('sess-offset','off:request',null,1,'off','request','{"data":{"text":"` + turn + `"}}','2026-12-01T04:00:01-06:00'),
	  ('sess-fraction','fr:request',null,1,'fr','request','{"data":{"text":"` + turn + `"}}','2026-12-01T10:00:00.500Z'),
	  ('sess-stale','st:request',null,1,'st','request','{"data":{"text":"` + turn + `"}}','2026-12-01T09:00:01.000Z');`
	db := autoclawSeed(t, sql)

	since, err := ParseAutoClawDBSince(db, time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	// "2026-12-01T04:00:01-06:00" IS 10:00:01Z, a second above the cutoff. As text
	// its hour "04" sorts below the cutoff's "09", so a raw compare drops it.
	if !autoclawHasSession(since, "sess-offset") {
		t.Errorf("the offset-spelled session newer than the watermark was dropped: %s", autoclawIDs(since))
	}
	// "…:00.500Z" is half a second after the whole-second cutoff "…:00.000". '.'
	// sorts below 'Z', so a raw compare calls the fraction older and drops it.
	if !autoclawHasSession(since, "sess-fraction") {
		t.Errorf("the fractional-second session newer than the watermark was dropped: %s", autoclawIDs(since))
	}
	// 09:00:01 is well below the cutoff: correctly excluded, under either code.
	if autoclawHasSession(since, "sess-stale") {
		t.Errorf("a session older than the watermark came back: %s", autoclawIDs(since))
	}
	// A session that comes back comes back WHOLE, not as a tail.
	if messages := autoclawMessagesOf(since, "sess-offset", turn); messages != 1 {
		t.Errorf("the returned offset session held %d turns, want its whole conversation present: %s", messages, autoclawIDs(since))
	}
}

// One instant, spelled three ways, every spelling sorting BELOW the cutoff as
// text while being above it as time: the session comes back once, with the
// replayed assistant turn counted once — not lost to a shape the filter
// mishandles, not doubled by the replay.
func TestAutoClawSinceSameInstantTwoSpellingsReadOnce(t *testing.T) {
	// All three rows are 2026-12-01T08:00:01.500Z, a whole half-second above the
	// cutoff. As text against the pre-fix RFC3339Nano cutoff "2026-12-01T08:00:01Z":
	// the "-07:00"/"-06:00" spellings lose on their hour ("01"/"02" < "08") and the
	// "Z" spelling loses because '.' sorts below 'Z'. updated_at sits under the
	// cutoff under either reading, so committed_at alone decides.
	sql := `insert into work_sessions values
	  ('sess-shape','2026-12-01T08:00:00.000Z','2026-12-01T08:00:00.000Z','Synthetic shape','',null,'o','w1');
	insert into neutral_session_entries values
	  ('sess-shape','sh:request',null,1,'sh','request','{"data":{"text":"synthetic shape prompt"}}','2026-12-01T01:00:01.500-07:00'),
	  ('sess-shape','sh:assistant',null,2,'sh','assistant','{"data":{"content":"synthetic shape answer","text":"synthetic shape answer","toolCalls":[]}}','2026-12-01T08:00:01.500Z'),
	  ('sess-shape','sh:assistant',null,3,'sh','assistant','{"data":{"content":"synthetic shape answer","text":"synthetic shape answer","toolCalls":[]}}','2026-12-01T02:00:01.500-06:00');`
	db := autoclawSeed(t, sql)
	// Watermark 08:00:02Z, one second of backoff → cutoff 08:00:01.
	since, err := ParseAutoClawDBSince(db, time.Date(2026, 12, 1, 8, 0, 2, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !autoclawHasSession(since, "sess-shape") {
		t.Fatalf("the same instant spelled with an offset / a fraction was dropped: %s", autoclawIDs(since))
	}
	if got := autoclawMessagesOf(since, "sess-shape", "synthetic shape answer"); got != 1 {
		t.Errorf("the same-instant assistant replay produced %d messages, want 1 (deduped on (session,entry), not by stamp shape)", got)
	}
	if got := autoclawMessagesOf(since, "sess-shape", "synthetic shape prompt"); got != 1 {
		t.Errorf("the request turn = %d, want 1 (no miss)", got)
	}
}

// A stamp SQLite cannot read must not vanish from the incremental path. deja
// already tolerates a numeric epoch stamp when it builds a session (parseTimeAny),
// so a store that holds one has to stay re-readable: an unreadable stamp is a
// reason to look at a session, not to hide it.
func TestAutoClawSinceKeepsAnUnreadableStamp(t *testing.T) {
	sql := `insert into work_sessions values
	  ('sess-epoch','1701345600','1701345605','Synthetic epoch','',null,'o','w1');
	insert into neutral_session_entries values
	  ('sess-epoch','ep:request',null,1,'ep','request','{"data":{"text":"epoch stamped turn"}}','1701345605');`
	db := autoclawSeed(t, sql)
	// A bare number sorts below every RFC3339 watermark as text ("1" < "2"), so a
	// raw compare drops the session forever; normalising to null keeps it.
	since, err := ParseAutoClawDBSince(db, time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !autoclawHasSession(since, "sess-epoch") {
		t.Errorf("a session with an unparseable stamp was dropped instead of kept: %s", autoclawIDs(since))
	}
}

// B1 — doctor bound the AutoClaw row to the full reader, so answering "does this
// store parse?" parsed every payload of every account. cursor, goose, hermes, zed
// and opencode each have a newest probe for exactly this; AutoClaw now does.
func TestAutoClawNewestProbeReadsOnlyNewestSession(t *testing.T) {
	// Appended after the fixture's rows, so these carry the highest rowids —
	// neutral_session_entries is append-only, making the last row the last entry
	// AutoClaw committed.
	sql := `insert into work_sessions values
	  ('sess-newest','2026-12-05T00:00:00.000Z','2026-12-05T00:00:05.000Z','Synthetic newest','',null,'o','ws-2');
	insert into neutral_session_entries values
	  ('sess-newest','new:request',null,1,'new','request','{"data":{"text":"the newest synthetic turn"}}','2026-12-05T00:00:01.000Z'),
	  ('sess-newest','new:assistant',null,2,'new','assistant','{"data":{"content":"ack","text":"ack","toolCalls":[]}}','2026-12-05T00:00:02.000Z');`
	db := autoclawSeed(t, sql)

	full, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(full) < 3 {
		t.Fatalf("full parse = %d sessions, want alpha + beta + newest", len(full))
	}

	newest, err := ParseAutoClawDBNewest(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(newest) != 1 {
		t.Fatalf("newest probe returned %d sessions, want just the newest: %s", len(newest), autoclawIDs(newest))
	}
	if newest[0].ID != "sess-newest" {
		t.Errorf("newest probe returned %q, want sess-newest (the last committed entry's session)", newest[0].ID)
	}
	// The probe still answers the question doctor asks: the session it names has
	// something to parse, so the store reads healthy rather than parsed-zero.
	if len(newest[0].Messages) == 0 {
		t.Fatal("newest probe returned a session with no messages")
	}
	if !messagesContain(newest[0].Messages, "the newest synthetic turn") {
		t.Errorf("newest probe lost the newest turn: %+v", newest[0].Messages)
	}
	// Title and workspace come from that one session's metadata row — the half a
	// sessions-only probe would miss.
	if newest[0].Title != "Synthetic newest" {
		t.Errorf("newest probe title = %q, want the session's own title", newest[0].Title)
	}
	if newest[0].Project != "synthetic/work-beta" {
		t.Errorf("newest probe project = %q, want ws-2's folder", newest[0].Project)
	}
}

// The newest committed entry can belong to a session someone deleted.
// autoclawLiveFilter drops a deleted session's turns downstream, so a probe that
// named the newest row without that guard would pick a session whose every entry
// is then filtered away and answer zero sessions for a store that parses fine.
func TestAutoClawNewestProbeSkipsANewestDeletedSession(t *testing.T) {
	sql := `insert into work_sessions values
	  ('sess-latest','2026-12-06T00:00:00.000Z','2026-12-06T00:00:05.000Z','Deleted newest','',
	   '2026-12-06T00:00:09.000Z','o','w8');
	insert into neutral_session_entries values
	  ('sess-latest','late:request',null,1,'late','request','{"data":{"text":"a deleted session turn"}}','2026-12-06T00:00:01.000Z');`
	db := autoclawSeed(t, sql)
	newest, err := ParseAutoClawDBNewest(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(newest) != 1 {
		t.Fatalf("newest probe returned %d sessions, want 1 live session, not the deleted newest: %s",
			len(newest), autoclawIDs(newest))
	}
	if newest[0].ID == "sess-latest" {
		t.Errorf("the probe returned the deleted session: %+v", newest[0])
	}
	// beta's last entry (11:00:06) is not the last row: the fixture appends a
	// duplicate assistant row for sess-alpha (make_runtime.sql line 103), so
	// alpha is the highest-rowid live session once the deleted newest is skipped.
	if newest[0].ID != "sess-alpha" {
		t.Errorf("newest live session = %q, want sess-alpha", newest[0].ID)
	}
}

// A store with no entries, and a store that is not there, both answer "nothing to
// show" rather than an error — the parser keeps the (nil, nil) contract the other
// newest probes hold.
func TestAutoClawNewestProbeOnAnEmptyStore(t *testing.T) {
	db := autoclawSeed(t, `delete from neutral_session_entries;`)
	ss, err := ParseAutoClawDBNewest(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 0 {
		t.Errorf("newest probe on a store with no entries = %s, want none", autoclawIDs(ss))
	}
	if _, err := ParseAutoClawDBNewest(filepath.Join(t.TempDir(), "absent.sqlite")); err != nil {
		t.Errorf("newest probe on a missing store = %v, want nil", err)
	}
}

// B3 — autoclawDBPath compared the root and the accounts directory with a
// byte-exact ==, while the file name and the "runtime" segment beside them folded
// case with EqualFold. On Windows the filesystem is case-insensitive, so a root
// spelled in another case (from APPDATA, a relocated DEJA_AUTOCLAW_ROOT, or a hook
// that re-derives the path) rejected the store's own parent and left an account
// AutoClaw wrote unread. The split-out …For form makes the Windows answer testable
// from a POSIX runner, the way underJoyClawStateFor is.
func TestAutoClawRootCompareIsCaseInsensitiveOnWindows(t *testing.T) {
	// A 64-hex account key AutoClaw would actually write; autoclawAccountKey only
	// requires the shape. Same synthetic key the suite already uses.
	const key = "2f3cf10033b5a7454543191655ee4e63638054f200bd984615deb1bfdec12c23"
	accountPath := `C:\Users\u\AppData\Roaming\AutoClaw\accounts\` + key + `\runtime\runtime.sqlite`
	// Same directory, root spelled in another case: still claimed, both layouts.
	if !autoclawDBPathFor("windows", accountPath, `C:\Users\U\AppData\Roaming\AUTOCLAW`) {
		t.Error("a differently-cased Windows root rejected its own account store")
	}
	if !autoclawDBPathFor("windows", `C:\appdata\roaming\autoclaw\runtime\runtime.sqlite`, `C:\APPDATA\Roaming\AutoClaw`) {
		t.Error("a differently-cased Windows root rejected its own legacy store")
	}
	// A trailing separator on the root names the same directory, not a child.
	if !autoclawDBPathFor("windows", accountPath, `C:\Users\u\AppData\Roaming\AutoClaw\`) {
		t.Error("a Windows root with a trailing separator rejected its own account store")
	}
	// Folding case must not fold structure: a sibling channel sharing only a
	// prefix, or a sibling accounts tree, stays rejected.
	if autoclawDBPathFor("windows", `C:\appdata\roaming\autoclaw-official\runtime\runtime.sqlite`, `C:\appdata\roaming\autoclaw`) {
		t.Error("a sibling channel root claimed the store")
	}
	if autoclawDBPathFor("windows", `C:\appdata\roaming\autoclawX\accounts\`+key+`\runtime\runtime.sqlite`, `C:\appdata\roaming\autoclaw`) {
		t.Error("a sibling accounts tree claimed the store")
	}
	// POSIX keeps case significant — /AutoClaw and /autoclaw are two directories —
	// so folding would claim a sibling store that is not ours.
	if autoclawDBPathFor("linux", "/home/u/.config/AutoClaw/runtime/runtime.sqlite", "/home/u/.config/autoclaw") {
		t.Error("a POSIX root matched a case-mismatched path; the fold leaked onto a case-sensitive platform")
	}
	if !autoclawDBPathFor("linux", "/home/u/.config/autoclaw/accounts/"+key+"/runtime/runtime.sqlite", "/home/u/.config/autoclaw") {
		t.Error("a POSIX root rejected its own correctly-cased account store")
	}
}

// B4 (metadata read) — the metadata query was unbounded: it read every live
// session through sqliteOutput (io.ReadAll of the whole answer) and the reader held
// one map entry per session. It is capped in rows now, with the truncation said as a
// partial diagnostic rather than left silent — and the row cap costs no session,
// because the entry stream that builds the conversations is untouched.
func TestAutoClawMetaReadIsBoundedAndSaid(t *testing.T) {
	defer func(n int) { autoclawMetaRowCap = n }(autoclawMetaRowCap)
	autoclawMetaRowCap = 3

	// Five live sessions with entries, inserted after the fixture's rows so they
	// carry the highest rowids — the cap keeps the newest-created (order rowid desc).
	sess := make([]string, 0, 5)
	ent := make([]string, 0, 5)
	for i := range 5 {
		day := string(rune('0' + i))
		sec := string(rune('0' + i))
		id := "sess-cap" + string(rune('a'+i))
		sess = append(sess, `('`+id+`','2026-12-0`+day+`T10:00:00.000Z','2026-12-0`+day+`T10:00:`+
			sec+`.000Z','Synthetic cap`+string(rune('A'+i))+`','',null,'o','w1')`)
		ent = append(ent, `('`+id+`','`+id+`:req',null,1,'`+id+`','request',`+
			`'{"data":{"text":"turn `+id+`"}}','2026-12-0`+day+`T10:00:`+sec+`.000Z')`)
	}
	db := autoclawSeed(t, `insert into work_sessions values `+strings.Join(sess, ",")+`;`+
		`insert into neutral_session_entries values `+strings.Join(ent, ",")+`;`)

	_, _ = DiagSnapshot() // drop anything the fixture build reported
	ss, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	// Every conversation still indexes, and with its turn: the cap bounds
	// metadata, never the read. The two oldest seeded sessions come back with an
	// empty title precisely because their metadata row was capped off.
	for i := range 5 {
		id := "sess-cap" + string(rune('a'+i))
		if !autoclawHasSession(ss, id) {
			t.Fatalf("session %q fell out of the parse — a metadata cap must not drop a session", id)
		}
		if got := autoclawMessagesOf(ss, id, "turn "+id); got != 1 {
			t.Errorf("session %q indexed %d copies of its turn, want 1", id, got)
		}
	}
	// At most the cap's worth of the seeded sessions carry a metadata title.
	titled := 0
	for _, s := range ss {
		if strings.HasPrefix(s.Title, "Synthetic cap") {
			titled++
		}
	}
	if titled != autoclawMetaRowCap {
		t.Errorf("%d seeded sessions carried a metadata title, want exactly the cap (%d)", titled, autoclawMetaRowCap)
	}
	// The cap is a partial read and it says so: the per-store diagnostics name it,
	// which index narrates and doctor --json carries (#814, #4341).
	if reason := DiagReasons()[db]; !strings.Contains(reason, "capped") {
		t.Errorf("partial diagnostic = %q, want one naming the metadata cap", reason)
	}
	if n := DiagMalformedCounts()[db]; n == 0 {
		t.Error("the capped metadata read left no skipped count; the truncation was silent")
	}
}

// B4 (one unbounded value) — a title is read for surfaces the index truncates to
// 60 runes, so megabytes in one column buy nothing and are exactly the payload that
// makes a store slow to read. The clip happens in SQL.
func TestAutoClawMetaTitleIsClippedInSQL(t *testing.T) {
	long := strings.Repeat("x", autoclawMetaTitleChars+4096)
	db := autoclawSeed(t, `insert into work_sessions values
	  ('sess-longtitle','2026-12-01T12:00:00.000Z','2026-12-01T12:00:05.000Z','`+long+`','',null,'o','w1');
	insert into neutral_session_entries values
	  ('sess-longtitle','lt:request',null,1,'lt','request','{"data":{"text":"a turn"}}','2026-12-01T12:00:01.000Z');`)
	ss, err := ParseAutoClawDB(db)
	if err != nil {
		t.Fatal(err)
	}
	got := autoclawSessionByID(t, ss, "sess-longtitle")
	if len(got.Title) > autoclawMetaTitleChars {
		t.Errorf("metadata title length = %d, want clipped to %d", len(got.Title), autoclawMetaTitleChars)
	}
	if len(got.Title) == 0 {
		t.Error("the title clip dropped the whole title")
	}
}

// B4 (discovery) — AutoClawDBs handed accounts/ to os.ReadDir, which materialises
// the entire listing before anything can stop it. The directory is now read in
// bounded batches, so the listing a discovery pass holds is capped by a constant.
func TestAutoClawDiscoveryBoundsAccountListing(t *testing.T) {
	defer func(n int) { autoclawAccountCap = n }(autoclawAccountCap)
	autoclawAccountCap = 2

	root := filepath.Join(t.TempDir(), "AutoClaw")
	t.Setenv("DEJA_AUTOCLAW_ROOT", root)
	const baseKey = "2f3cf10033b5a7454543191655ee4e63638054f200bd984615deb1bfdec12c2" // 63 hex
	for i := range 5 {
		key := baseKey + string(rune('a'+i)) // 64 hex chars
		if len(key) != 64 {
			t.Fatalf("test key length = %d, want 64", len(key))
		}
		db := filepath.Join(root, "accounts", key, "runtime", "runtime.sqlite")
		if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(db, []byte("SQLite format 3\x00synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dbs := AutoClawDBs()
	if len(dbs) != autoclawAccountCap {
		t.Fatalf("AutoClawDBs returned %d stores, want the listing cap (%d): %v", len(dbs), autoclawAccountCap, dbs)
	}
	// The bound is a ceiling, not a filter that changes what fits under it: with
	// the cap restored, every account is found again.
	autoclawAccountCap = 2000
	if all := AutoClawDBs(); len(all) != 5 {
		t.Errorf("with the cap restored AutoClawDBs = %d stores, want all 5", len(all))
	}
}
