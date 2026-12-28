package sources

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// QwenWorkRoots are the configuration directories of Qwen Work (千问办公,
// QwenWorkCN). They are distinct from ~/.qwen, which belongs to the separate
// Qwen Code CLI product parsed by qwen.go. QwenWorkCN uses ~/.qwenworkcn and
// its global QwenWork edition uses ~/.qwenwork; both are read so a machine
// with either or both installed has its sessions found.
//
// DEJA_QWENWORK_ROOTS replaces the list with a path-list (os.PathListSeparator),
// and DEJA_QWENWORK_ROOT relocates one additional root for tests and imports.
func QwenWorkRoots() []string {
	if list := os.Getenv("DEJA_QWENWORK_ROOTS"); list != "" {
		var out []string
		for _, p := range filepath.SplitList(list) {
			if p != "" {
				out = append(out, filepath.Clean(p))
			}
		}
		return dedupQwenWorkPaths(out)
	}
	def := qwenWorkDefaultRoots()
	if extra := os.Getenv("DEJA_QWENWORK_ROOT"); extra != "" {
		def = append(def, filepath.Clean(extra))
	}
	return dedupQwenWorkPaths(def)
}

func dedupQwenWorkPaths(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range in {
		key := p
		if filepath.Separator == '\\' {
			key = strings.ToLower(p)
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	return out
}

// QwenWorkDefaultRoot is where Qwen Work CN keeps its transcripts, named for
// `deja doctor` and the format registry on a machine with no install.
func QwenWorkDefaultRoot() string { return filepath.Join(Home(), ".qwenworkcn") }

// qwenWorkDefaultRoots are the built-in CN and global edition roots.
func qwenWorkDefaultRoots() []string {
	return []string{
		filepath.Join(Home(), ".qwenworkcn"),
		filepath.Join(Home(), ".qwenwork"),
	}
}

// QwenWorkProjectsDirs are the legacy Claude-shaped transcript roots under
// each Qwen Work root. Qwen Work 2.9.1 writes its canonical session store to
// SQLite instead; these directories still hold sessions from earlier builds
// and imports.
func QwenWorkProjectsDirs() []string {
	roots := QwenWorkRoots()
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		out = append(out, filepath.Join(root, "projects"))
	}
	return out
}

// QwenWorkSessionFiles lists every JSONL transcript under the projects roots.
func QwenWorkSessionFiles() []string {
	dirs := QwenWorkProjectsDirs()
	out := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		out = append(out, walkFiles(dir, func(p string) bool {
			return ingestio.HasExt(p, ".jsonl")
		})...)
	}
	return dedupQwenWorkPaths(out)
}

// qwenWorkDBName is the flash-cli engine mirror's store file. It is matched and
// listed ignoring ASCII case, the way ingestio.HasExt and the agents.db matcher
// do: NTFS is case-insensitive so a walk hands back the file's real spelling,
// and a person or an importer who renamed a copy (QWENWORK.DB) must not lose it
// from the registry's claim or from a listing.
const qwenWorkDBName = "qwenwork.db"

// qwenWorkFindCaseFolded returns the store file `want` under dir, ignoring
// ASCII case when the exact spelling is not there. The exact path is tried
// first so a normally-named store — on any platform — costs one os.Stat as
// before; only a miss pays a directory listing to find a renamed copy. "" when
// the store is not under dir at all.
//
// The fold is deliberate on every platform, not only on the case-insensitive
// filesystems: the name is Qwen Work's own and a case variant is the same
// store, so POSIX lists a QWENWORK.DB copy too. Where both spellings exist on
// a case-sensitive filesystem the exact name wins — one store, the canonical
// one, rather than two readings of the same conversation.
func qwenWorkFindCaseFolded(dir, want string) string {
	if dir == "" {
		return ""
	}
	exact := filepath.Join(dir, want)
	if _, err := os.Stat(exact); err == nil {
		return exact
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if !e.IsDir() && strings.EqualFold(e.Name(), want) {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// QwenWorkDBs lists the flash-cli qwenwork.db stores under the configured
// roots: the 2.9.1 engine mirror `<root>/.harness/flash-cli/qwenwork/qwenwork.db`
// and the older v2 identity copies
// `<root>/v2/1/identities/*/qwapp/qwenwork.db`. The store name matches
// ignoring case (qwenWorkFindCaseFolded).
func QwenWorkDBs() []string {
	var out []string
	for _, root := range QwenWorkRoots() {
		if p := qwenWorkFindCaseFolded(filepath.Join(root, ".harness", "flash-cli", "qwenwork"), qwenWorkDBName); p != "" {
			out = append(out, p)
		}
		out = append(out, qwenWorkIdentityDBs(root)...)
	}
	return dedupQwenWorkPaths(out)
}

// qwenWorkIdentityDBs globs the per-identity qwenwork.db copies under root. The
// fixed directory segments (v2/1/identities, qwapp) are Qwen Work's own names;
// the identity hash between them is the wildcard, and the store file itself is
// matched ignoring case.
func qwenWorkIdentityDBs(root string) []string {
	dirs, _ := filepath.Glob(filepath.Join(root, "v2", "1", "identities", "*", "qwapp"))
	var out []string
	for _, dir := range dirs {
		if p := qwenWorkFindCaseFolded(dir, qwenWorkDBName); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// QwenWorkDBMatch reports whether p is a Qwen Work qwenwork.db store under one
// of the configured roots. The base name matches ignoring ASCII case so a
// registry claim on a walk-discovered store survives its real spelling.
func QwenWorkDBMatch(p string) bool {
	if p == "" || !strings.EqualFold(filepath.Base(p), qwenWorkDBName) {
		return false
	}
	for _, root := range QwenWorkRoots() {
		if ingestio.UnderRoot(p, root, ".db") {
			return true
		}
	}
	return false
}

// QwenWorkFiles lists every store deja reads for this harness, for discovery
// and `deja doctor`: the legacy JSONL transcripts, the 2.9.1 flash-cli
// qwenwork.db engine mirror and the current app-data agents.db store.
func QwenWorkFiles() []string {
	out := append(QwenWorkSessionFiles(), QwenWorkDBs()...)
	return append(out, QwenWorkAgentsDBs()...)
}

// QwenWorkUnderRoot reports whether p is a Qwen Work transcript belonging to
// one of the configured roots, so the registry claims it without stealing a
// Claude or Qwen Code transcript.
func QwenWorkUnderRoot(p string) bool {
	if p == "" {
		return false
	}
	for _, dir := range QwenWorkProjectsDirs() {
		if ingestio.UnderRoot(p, dir, ".jsonl") {
			return true
		}
	}
	return false
}

// LoadQwenWork reads every Qwen Work session on this machine from all three
// storage generations: the legacy JSONL transcripts, the 2.9.1 qwenwork.db
// engine mirror, and the current app-data agents.db store. Same-id records
// from more than one generation share one key (JSONL file uuid ==
// sub_chats.session_id in agents.db) and the index folds them with agents.db
// as the owner; where the ids do not meet (qwenwork.db's ses_ ids), each
// generation keeps its own key. Keeping the readers side by side is deliberate:
// no generation is dropped, and no path matcher claims another harness's files.
func LoadQwenWork() []model.Session {
	out := parseFiles(QwenWorkSessionFiles(), ParseQwenWorkFile)
	for _, db := range QwenWorkDBs() {
		ss, err := ParseQwenWorkDB(db)
		out = append(out, dbRead(db, ss, err)...)
	}
	for _, db := range QwenWorkAgentsDBs() {
		ss, err := ParseQwenWorkAgentsDB(db)
		out = append(out, dbRead(db, ss, err)...)
	}
	return out
}

// ParseQwenWorkFile reads one Qwen Work JSONL transcript. The lines are
// Claude Code-shaped, but Qwen Work's user records carry the human's words in
// humanInput while message.content holds system-injected reminders, and the
// project folder name is a storage slug rather than an encoded cwd.
func ParseQwenWorkFile(path string) ([]model.Session, error) {
	return parseQwenWorkFileFromOffset(path, 0)
}

// ParseQwenWorkFileFromOffset reads a Qwen Work transcript from offset on.
func ParseQwenWorkFileFromOffset(path string, offset int64) ([]model.Session, error) {
	return parseQwenWorkFileFromOffset(path, offset)
}

func parseQwenWorkFileFromOffset(path string, offset int64) ([]model.Session, error) {
	seedProject, seedCWD := "", ""
	if offset > 0 {
		seedProject, seedCWD = qwenWorkHeaderMeta(path, offset)
	}
	return parseQwenWorkScan(path, seedProject, seedCWD, func(fn func([]byte)) error {
		return scanJSONLBytes(path, offset, fn)
	})
}

// qwenWorkHeaderMeta recovers the project and cwd a resumed read would lose
// because they were recorded only before offset: the workspace-directories
// record and the first external cwd. The prefix read is bounded so a long
// transcript is not read whole on every append.
func qwenWorkHeaderMeta(path string, offset int64) (project, cwd string) {
	const headerCap = 256 << 10
	readLen := min(offset, headerCap)
	if readLen <= 0 {
		return "", ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, readLen)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", ""
	}
	buf = buf[:n]
	for len(buf) > 0 {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			break
		}
		line := trimJSONSpace(buf[:i])
		buf = buf[i+1:]
		if len(line) == 0 {
			continue
		}
		var v qwenWorkLine
		if json.Unmarshal(line, &v) != nil {
			continue
		}
		switch v.Type {
		case "workspace-directories":
			if project == "" {
				project = qwenWorkProjectFromDirs(v.Directories)
			}
		case "user", "assistant":
			if cwd == "" && v.CWD != "" && !qwenWorkInternalDir(v.CWD) {
				cwd = v.CWD
			}
		}
	}
	return project, cwd
}

// parseQwenWorkScan reads the lines a scan hands over. Qwen Work's structure
// is Claude Code's, so the shared classifier reads tool calls, commands, edits
// and file records; only the transcript envelope and the project source are
// this harness's own.
func parseQwenWorkScan(path, seedProject, seedCWD string, scan func(func([]byte)) error) ([]model.Session, error) {
	s := model.Session{
		Harness: "qwenwork",
		ID:      strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		Project: "-",
		Path:    path,
	}
	// Project comes from workspace-directories, never from the slug folder
	// name: Qwen Work mixes task workspaces and `-sessions-<hash>-mnt`
	// copies into the same projects/ tree. A transcript with no such record
	// falls back to its own cwd, also excluding workspaces inside its roots.
	project := seedProject
	cwd := seedCWD
	commandAt := map[string][]int{}
	editAt := map[string][]int{}
	droppedEdits := map[int]bool{}
	err := scan(func(line []byte) {
		var v qwenWorkLine
		if json.Unmarshal(line, &v) != nil {
			diagMalformedLine(path)
			return
		}
		switch v.Type {
		case "workspace-directories":
			if project == "" {
				project = qwenWorkProjectFromDirs(v.Directories)
			}
			return
		case "user", "assistant":
		default:
			return
		}
		if cwd == "" && v.CWD != "" && !qwenWorkInternalDir(v.CWD) {
			cwd = v.CWD
		}
		if v.SessionID != "" {
			s.ID = v.SessionID
		}
		t := claudeTime(v.Timestamp)
		s.Touch(t)
		if v.Message != nil {
			s.SetModel("", v.Message.Model)
		}
		content, role, text := qwenWorkContent(v)
		if text != "" {
			s.Messages = append(s.Messages, model.Message{Role: role, Text: text, Time: t})
		}
		if content != nil {
			claudeAppendToolRecords(&s, content, t, "", commandAt, editAt, droppedEdits, nil, nil)
		}
	})
	if len(droppedEdits) > 0 {
		kept := s.Messages[:0]
		for i, m := range s.Messages {
			if !droppedEdits[i] {
				kept = append(kept, m)
			}
		}
		s.Messages = kept
	}
	if project == "" {
		project = qwenWorkProjectFromDir(cwd)
	}
	if len(s.Messages) == 0 {
		return nil, err
	}
	// Qwen Work's project is the workspace directory it recorded, or one of
	// the files the session touched; the slug folder name never answers it.
	observed := project != ""
	if observed {
		s.Project = project
	}
	resolveDirProject(&s)
	if observed {
		s.ProjectFromDir = false
	} else {
		s.Project = "-"
		s.ProjectFromDir = true
	}
	return []model.Session{s}, err
}

type qwenWorkLine struct {
	Type        string          `json:"type"`
	SessionID   string          `json:"sessionId"`
	Timestamp   json.RawMessage `json:"timestamp"`
	Message     *claudeMessage  `json:"message"`
	HumanInput  *qwenWorkInput  `json:"humanInput"`
	Directories []string        `json:"directories"`
	CWD         string          `json:"cwd"`
}

type qwenWorkInput struct {
	Text string `json:"text"`
}

// qwenWorkContent returns the shared Claude content blocks, the role and the
// text to index for one user or assistant record.
//
// Qwen Work wraps the human's request in message.content with <system-reminder>
// blocks around it, and puts the original wording in humanInput.text. When
// humanInput is present it is the human turn; without it a user record is a
// tool_result carrier (its text is indexed by claudeAppendToolRecords).
func qwenWorkContent(v qwenWorkLine) (*claudeContent, string, string) {
	if v.Message == nil {
		return nil, "", ""
	}
	content := splitClaudeContent(v.Message.Content)
	role := v.Message.Role
	if role == "" {
		role = v.Type
	}
	if v.Type == "user" && v.HumanInput != nil {
		if text := strings.TrimSpace(v.HumanInput.Text); text != "" {
			return content, "user", text
		}
	}
	if v.Type == "assistant" && content != nil {
		// Assistant records can carry injected system blocks too; skip blocks
		// that start with <system so only the model's words are indexed.
		return content, role, qwenWorkVisibleText(content)
	}
	return content, role, ""
}

// qwenWorkVisibleText joins the text blocks of a content array, skipping
// harness-injected <system…> blocks, and marks tool-only user records as tool
// output so the shared classifier can read them.
func qwenWorkVisibleText(c *claudeContent) string {
	var b strings.Builder
	for _, item := range c.items {
		item = trimJSONSpace(item)
		if len(item) == 0 || item[0] != '{' {
			continue
		}
		var part struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(item, &part) != nil {
			continue
		}
		text := part.Text
		if part.Type == "tool_result" || strings.HasPrefix(strings.TrimSpace(text), "<system") {
			continue
		}
		if text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
	}
	return b.String()
}

// qwenWorkProjectFromDirs picks the user's project folder from a
// workspace-directories record. Directory 0 is Qwen Work's own temporary
// workspace under one of its roots; the first entry outside every Qwen Work
// root is the folder the person selected. The slug directory name is never
// used.
func qwenWorkProjectFromDirs(dirs []string) string {
	for _, d := range dirs {
		if d == "" || qwenWorkInternalDir(d) {
			continue
		}
		if name := cwdProjectName(d); name != "" {
			return name
		}
	}
	return ""
}

// qwenWorkProjectFromDir names the project from a recorded directory, or ""
// when the directory is one of Qwen Work's own internal workspaces.
func qwenWorkProjectFromDir(dir string) string {
	if dir == "" || qwenWorkInternalDir(dir) {
		return ""
	}
	return cwdProjectName(dir)
}

// qwenWorkInternalDir reports whether dir is one of Qwen Work's own
// workspaces: the task workspaces and project copies it creates live under
// the configured roots (DEJA_QWENWORK_ROOTS replaces them and
// DEJA_QWENWORK_ROOT adds one), never under the person's project folder.
// Transcripts written on another machine keep the built-in root layout, so
// the default roots' directory components mark those workspaces too.
func qwenWorkInternalDir(dir string) bool {
	if dir == "" {
		return false
	}
	p := qwenWorkPathKey(dir)
	for _, root := range QwenWorkRoots() {
		if qwenWorkWithin(p, qwenWorkPathKey(root)) {
			return true
		}
	}
	for _, root := range qwenWorkDefaultRoots() {
		name := filepath.Base(root)
		for part := range strings.SplitSeq(filepath.ToSlash(p), "/") {
			if strings.EqualFold(part, name) {
				return true
			}
		}
	}
	return false
}

func qwenWorkWithin(p, r string) bool {
	if p == r {
		return true
	}
	rel, err := filepath.Rel(r, p)
	if err != nil || rel == "." || rel == ".." {
		return false
	}
	return !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// qwenWorkPathKey normalises a path for containment checks; Windows paths
// compare case-insensitively, like dedupQwenWorkPaths does.
func qwenWorkPathKey(p string) string {
	p = filepath.Clean(p)
	if filepath.Separator == '\\' {
		p = strings.ToLower(p)
	}
	return p
}

// qwenWorkResumes leaves incremental reads to the shared Claude exit rule.
func qwenWorkResumes(path string, offset int64) bool {
	return claudeExitResumes(path, offset)
}
