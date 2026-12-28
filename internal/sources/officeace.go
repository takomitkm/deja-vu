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
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	// officeAceEnvelopeType is the one envelope type the shard protocol
	// writes; anything else is a document of another kind deja does not read.
	officeAceEnvelopeType = "conversation.event"
	// officeAceProtocolVersion is the envelope version this reader was
	// measured against.
	officeAceProtocolVersion = 1
	// officeAceCutoverDir names the directory holding the migration's own
	// bookkeeping beside the store, and officeAceCutoverFiles the two files
	// measured there (the manifest and its empty dump). Named by hand so an
	// unexpected cutover file still shows up in doctor.
	officeAceCutoverDir = "redis-cutover"
)

// officeAceCutoverFiles lists the proven cutover metadata by name — the files
// deja has seen the app write, not a glob for whatever a future version adds.
var officeAceCutoverFiles = []string{"manifest.json", "dump.jsonl"}

// officeAceInstallDir resolves the data directory of a portable Windows
// OfficeAce install (<install>/data, holding conversation-events/ and
// storage.sqlite) from the location the app records at install time. It is
// indirected so a test can say a portable install is present (or absent)
// without touching the real registry; off Windows it answers "".
//
// The platform probe is memoised for the process: OfficeAceEventRoots runs for
// every file the registry's Match tests, and uncached each of those opened the
// registry key and read two values. Replacing officeAceInstallDir with a plain
// function (SetOfficeAceInstallDirForTest does, as the openclaw gateway probe's
// tests do) bypasses the memo; ResetOfficeAceInstallDirCacheForTest re-arms it.
var officeAceInstallDir = officeAceInstallDirMemo()

// officeAceInstallDirProbe is the uncached platform lookup.
var officeAceInstallDirProbe = readOfficeAceInstallDirRegistry

// officeAceInstallDirMemo returns the probe's answer once per process: the
// install directory cannot change inside one run.
func officeAceInstallDirMemo() func() string {
	return sync.OnceValue(func() string { return officeAceInstallDirProbe() })
}

// ResetOfficeAceInstallDirCacheForTest re-arms the memoised lookup, for tests
// that count probe calls or need a fresh answer.
func ResetOfficeAceInstallDirCacheForTest() { officeAceInstallDir = officeAceInstallDirMemo() }

// SetOfficeAceInstallDirForTest replaces the portable-install lookup and
// returns a function restoring the previous answer. Exported for the callees
// outside this package (doctor, bench) whose rows and detection route through
// the same discovery: the registry has no fake under a unit test.
func SetOfficeAceInstallDirForTest(fn func() string) func() {
	prev := officeAceInstallDir
	officeAceInstallDir = fn
	return func() { officeAceInstallDir = prev }
}

// officeAceLookupEnv reads name from the process environment with a
// case-insensitive fallback, the way Windows resolves variable names: the
// registry value may spell %LocalAppData% while a POSIX test can only set
// LocalAppData.
func officeAceLookupEnv(name string) (string, bool) {
	if v, ok := os.LookupEnv(name); ok {
		return v, true
	}
	for _, entry := range os.Environ() {
		if k, v, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

// officeAceExpandPercent resolves %VAR% references in a REG_EXPAND_SZ value in
// one left-to-right pass, like the zcode installer's expandPercentEnv
// (cmd/deja/install_zcode.go:600). A known variable's value is copied as-is
// and never rescanned, so a self-referential value (%A% holding "%A%") or two
// values naming each other cannot loop. An unknown name, an empty name (`%%`)
// and an unclosed marker stay verbatim: a path naming a variable the reader
// does not have keeps that name for the caller's store check to reject rather
// than silently shrinking to a wrong directory.
func officeAceExpandPercent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '%' {
			b.WriteByte(s[i])
			i++
			continue
		}
		end := strings.IndexByte(s[i+1:], '%')
		if end <= 0 {
			b.WriteByte('%')
			i++
			continue
		}
		if val, ok := officeAceLookupEnv(s[i+1 : i+1+end]); ok {
			b.WriteString(val)
			i += end + 2
			continue
		}
		b.WriteByte('%')
		i++
	}
	return b.String()
}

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

// officeAceResolvedPath is p with symlinks and junctions resolved when the
// filesystem can name the target; a path that cannot be resolved (not created
// yet, say) keeps its cleaned spelling.
func officeAceResolvedPath(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return clean
}

// officeAceRootKey is the identity two OfficeAce paths are compared by. On
// Windows the filesystem is case-insensitive and a junction names its target,
// so C:\X, c:\x and a junction beside them are one directory; everywhere the
// symlink target is resolved and case stays significant, as the filesystem
// there is (POSIX /Store and /store are two directories).
func officeAceRootKey(p string) string { return officeAceRootKeyFor(runtime.GOOS, p) }

// officeAceRootKeyFor answers officeAceRootKey for an explicit host OS, so
// the Windows case fold is testable from a POSIX runner.
func officeAceRootKeyFor(goos, p string) string {
	key := officeAceResolvedPath(p)
	if goos == "windows" {
		return strings.ToLower(slashed(key))
	}
	return key
}

// officeAceRelUnder is filepath.Rel(root, p) when p sits below root, and
// "" otherwise. The same p spelled through another name for root (a junction
// or symlink, or another case on Windows) is resolved and asked again, so the
// fast lexical answer costs no syscall for the paths a walk hands back.
func officeAceRelUnder(cleanRoot, p string) (string, bool) {
	if rel, ok := officeAceRelClean(cleanRoot, filepath.Clean(p)); ok {
		return rel, true
	}
	resolvedRoot := officeAceResolvedPath(cleanRoot)
	resolvedP := officeAceResolvedPath(p)
	if resolvedRoot == cleanRoot && resolvedP == filepath.Clean(p) {
		return "", false
	}
	return officeAceRelClean(resolvedRoot, resolvedP)
}

func officeAceRelClean(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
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
	seen := map[string]bool{officeAceRootKey(primary): true}
	addDir := func(cand string) {
		clean := filepath.Clean(cand)
		key := officeAceRootKey(clean)
		if seen[key] {
			return
		}
		if fi, err := os.Stat(clean); err == nil && fi.IsDir() {
			seen[key] = true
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

// OfficeAceEventFiles lists every event shard under all known roots. Only
// <root>/<thread>/<lo>-<hi>.json is a shard: the root's own files and a
// deeper scratch tree name no thread, and every caller below folds a shard
// into its whole parent directory, so a loose match reads the wrong store.
func OfficeAceEventFiles() []string {
	roots := OfficeAceEventRoots()
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		out = append(out, walkFiles(root, func(p string) bool {
			return isOfficeAceShard(filepath.Base(p)) && officeAceThreadDirUnder(root, p) != ""
		})...)
	}
	return out
}

// OfficeAceSidecarFiles lists the store's own bookkeeping by name, not by
// sweeping the tree for everything that is not a shard: each thread's
// thread.json (the metadata the reader reads), the storage.sqlite beside each
// store directory and its -wal/-shm companions, and the measured migration
// cutover files. Naming the shapes keeps doctor's "not recognised here" alive —
// an unknown .json at the wrong level, or a pseudo-shard, must still be counted
// as a transcript deja could not read — and skips the whole-root walk the
// negation needed on every doctor pass.
func OfficeAceSidecarFiles() []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		clean := filepath.Clean(p)
		if seen[clean] {
			return
		}
		seen[clean] = true
		out = append(out, clean)
	}
	for _, root := range OfficeAceEventRoots() {
		store := filepath.Dir(root)
		// The thread metadata in each thread directory — a shard's parent is
		// one of these directories, so a thread.json beside a real shard is
		// listed without walking the shards themselves.
		if entries, err := os.ReadDir(root); err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				threadFile := filepath.Join(root, e.Name(), officeAceThreadFile)
				if _, err := os.Stat(threadFile); err == nil {
					add(threadFile)
				}
			}
		}
		// The SQLite store and its write-ahead companions, when present.
		db := filepath.Join(store, officeAceDBFile)
		for _, cand := range []string{db, db + "-wal", db + "-shm"} {
			if _, err := os.Stat(cand); err == nil {
				add(cand)
			}
		}
		// The migration cutover files, each only when present.
		for _, name := range officeAceCutoverFiles {
			cut := filepath.Join(store, officeAceCutoverDir, name)
			if _, err := os.Stat(cut); err == nil {
				add(cut)
			}
		}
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

// officeAceThreadDirUnder returns the thread directory holding p, when p sits
// exactly one level under a conversation-events root: the on-disk shape is
// <root>/<thread>/<lo>-<hi>.json, the depth-2 walk compactionPlanOfficeAce
// mirrors. A file directly in the root names no thread, and a deeper scratch
// tree names the wrong one — every reader folds a shard into its whole parent
// directory, so both would parse the wrong store. Another spelling of the
// same directory (a junction or symlink on the way, or another case on
// Windows) names the same thread and is recognised too.
func officeAceThreadDirUnder(root, p string) string {
	cleanRoot := filepath.Clean(root)
	rel, ok := officeAceRelUnder(cleanRoot, p)
	if !ok {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 || parts[0] == "" || parts[0] == "." {
		return ""
	}
	return filepath.Join(cleanRoot, parts[0])
}

// IsOfficeAceEventFile reports whether p is an OfficeAce event shard under a
// discovered conversation-events root.
func IsOfficeAceEventFile(p string) bool {
	if p == "" || !isOfficeAceShard(filepath.Base(p)) {
		return false
	}
	clean := filepath.Clean(p)
	for _, root := range OfficeAceEventRoots() {
		if officeAceThreadDirUnder(root, clean) != "" {
			return true
		}
	}
	return false
}

// OfficeAceDB returns the metadata database beside the primary event store.
func OfficeAceDB() string { return filepath.Join(OfficeAceDataDir(), officeAceDBFile) }

// OfficeAceStoreDirs lists the data directory beside every discovered
// conversation-events root, primary first. Doctor and bench probe these
// rather than OfficeAceDataDir alone: a store that exists only in the legacy
// ~/.office-claw/data tree or a portable install's <install>/data keeps its
// history in a directory the primary default does not name.
func OfficeAceStoreDirs() []string {
	roots := OfficeAceEventRoots()
	out := make([]string, 0, len(roots))
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		dir := filepath.Clean(filepath.Dir(root))
		key := officeAceRootKey(dir)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, dir)
	}
	return out
}

// OfficeAceDBs lists the storage.sqlite beside every discovered
// conversation-events root, mirroring OfficeAceEventRoots.
func OfficeAceDBs() []string {
	var out []string
	seen := map[string]bool{}
	for _, root := range OfficeAceEventRoots() {
		db := filepath.Clean(filepath.Join(filepath.Dir(root), officeAceDBFile))
		key := officeAceRootKey(db)
		if seen[key] {
			continue
		}
		seen[key] = true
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
	key := officeAceRootKey(p)
	for _, db := range OfficeAceDBs() {
		if officeAceRootKey(db) == key {
			return true
		}
	}
	return false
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
	failed      bool
}

// LoadOfficeAce is the cold load for the registry. ParseOfficeAceShard folds
// every shard beside the one it is handed into one session, so a thread with
// two shards is one store read twice if each shard is handed over separately:
// the load parses one path per thread directory. The full shard list stays
// what discovery and the incremental ingest report, since any shard changing
// re-reads its directory.
func LoadOfficeAce() []model.Session {
	files := append([]string(nil), OfficeAceEventFiles()...)
	slices.Sort(files)
	one := make([]string, 0, len(files))
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		key := officeAceRootKey(filepath.Dir(f))
		if seen[key] {
			continue
		}
		seen[key] = true
		one = append(one, f)
	}
	return parseFiles(one, ParseOfficeAceShard)
}

// ParseOfficeAceShard parses the whole session directory a shard belongs to.
// Shards of one thread share a sequence space and may overlap or arrive out of
// order, so a single shard is always folded into every other shard beside it.
func ParseOfficeAceShard(path string) ([]model.Session, error) {
	return parseOfficeAceDir(filepath.Dir(path))
}

// officeAceEnvelopeReject says why an event cannot be folded into the thread
// whose directory holds it, or "" when it can. The shard protocol stamps every
// conversation event with type "conversation.event", protocolVersion 1 and the
// thread's own threadId (the directory name is sha256(threadId)), so an
// element naming another document type, an unknown protocol version or another
// thread belongs to a different conversation: it is skipped and counted (see
// diagUnusableRecord) the way a malformed line of another reader is, never an
// error — one stray element must not cost the thread its messages. An empty
// field has nothing to contradict and is accepted, so a partial or synthetic
// shard without the envelope fields still parses.
func officeAceEnvelopeReject(ev officeAceEnvelope, threadID string) string {
	if ev.Type != "" && ev.Type != officeAceEnvelopeType {
		return "unknown envelope type"
	}
	if ev.ProtocolVersion != 0 && ev.ProtocolVersion != officeAceProtocolVersion {
		return "unsupported protocolVersion"
	}
	if threadID != "" && ev.ThreadID != "" && ev.ThreadID != threadID {
		return "threadId does not match thread.json"
	}
	return ""
}

// officeAceEventRecordID names a skipped event for the ingest diagnostics: its
// eventId when the writer stamped one, else its sequence number.
func officeAceEventRecordID(ev officeAceEnvelope) string {
	if ev.EventID != "" {
		return ev.EventID
	}
	if ev.Seq > 0 {
		return "seq-" + strconv.FormatInt(ev.Seq, 10)
	}
	return "event"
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
	threadID := officeAceThreadID(dir)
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
		for _, ev := range batch {
			if reason := officeAceEnvelopeReject(ev, threadID); reason != "" {
				diagUnusableRecord(shard, officeAceEventRecordID(ev), "officeace: "+reason)
				continue
			}
			events = append(events, ev)
		}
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
	seenSeq := map[int64]bool{}
	seenEventID := map[string]bool{}
	for _, ev := range events {
		// Overlapping shards repeat events. seq and eventId each identify an
		// event on their own: either non-empty value already seen is a repeat,
		// and an event with seq 0 (never assigned one) is still deduped by a
		// non-empty eventId, so a shard that repeats without a sequence number
		// does not double its text.
		if ev.Seq > 0 && seenSeq[ev.Seq] {
			continue
		}
		if ev.EventID != "" && seenEventID[ev.EventID] {
			continue
		}
		if ev.Seq > 0 {
			seenSeq[ev.Seq] = true
		}
		if ev.EventID != "" {
			seenEventID[ev.EventID] = true
		}
		if ev.Payload == nil {
			ev.Payload = json.RawMessage("{}")
		}
		ts := officeAceMillis(ev.Timestamp)
		t := getTurn(ev.TurnID)
		if ts.After(t.lastTime) {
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
				// The app marks a failed call in payload.status (error, failed,
				// cancelled, refused, denied) — the same vocabulary failedCall
				// reads for the other readers.
				t.results[p.ToolCallID] = officeAceToolResult{
					id: p.ToolCallID, content: p.Content, time: ts,
					failed: failedCall(p.Status),
				}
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
			s.AddToolCall(call.name, res.failed)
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
