package sources

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// JoyClaw (JoyClaw 0.2.1) is an Electron desktop client whose bundled
// openclaw 2026.4.15 drives @mariozechner/pi-coding-agent 0.66.1. It sets
// OPENCLAW_STATE_DIR to the app's own userData/state directory, so its agents
// write pi-family v3 transcripts under:
//
//	%APPDATA%\JoyClaw\state\agents\<agentId>\sessions\<sessionId>.jsonl
//	~/Library/Application Support/JoyClaw/state/agents/<agentId>/sessions/*.jsonl
//	~/.config/JoyClaw/state/agents/<agentId>/sessions/*.jsonl
//
// A sessions.json title index sits beside the transcripts. It is store
// metadata, not a conversation, and is listed by JoyClawSidecarFiles.
//
// The envelope is pi's, not OpenClaw's Claude-shaped one: a `session` header
// (version, id, timestamp, cwd, parentSession?), typed `message` entries whose
// content blocks are thinking/text/image/toolCall (arguments an object),
// top-level toolResult messages with toolCallId/toolName/content/isError, and
// the metadata entries model_change, session_info, compaction (summary,
// firstKeptEntryId, tokensBefore), branch_summary, thinking_level_change,
// label, custom_message and reset_boundary. parsePiShaped handles all of it.
//
// The path is what distinguishes JoyClaw from OpenClaw: the same pi v3 sample
// under OpenClaw's root belongs to openclaw, and under JoyClaw's root belongs
// to joyclaw. DEJA_JOYCLAW_ROOT replaces the agents root for tests and moved
// stores.
//
// Heartbeat boundary (known, verified 2026-12-29): the shared pi reader strips
// OpenClaw's gateway heartbeat polls only under the openclaw harness —
// parsePiShaped sets r.openclaw from the harness name and pi.go's line reader
// gates skipHeartbeat (openclaw_lineage.go) on it — so a joyclaw session keeps
// any poll lines verbatim. The real JoyClaw 0.2.1 store holds none: both live
// transcripts and both sessions.json indexes are free of heartbeat lines, and
// no message carries a provenance field. The ack shapes skipHeartbeat matches
// (NO_REPLY since 2026.10, HEARTBEAT_OK since 2026.7) postdate the bundled
// openclaw 2026.4.15. If a future bundle starts writing polls, extend
// skipHeartbeat to the joyclaw path; those shapes are pinned by
// TestOpenClawHeartbeatPollsAreNotTurns and TestOpenClawHeartbeatOKIsNotATurn.

// JoyClawAppDataDir is the Electron userData directory of the app.
func JoyClawAppDataDir() string {
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(Home(), "Library", "Application Support", "JoyClaw")
	case "windows":
		app := strings.TrimSpace(os.Getenv("APPDATA"))
		if app == "" {
			app = filepath.Join(Home(), "AppData", "Roaming")
		}
		return filepath.Join(app, "JoyClaw")
	default:
		cfg := ospaths.XDGConfigHome()
		if cfg == "" {
			cfg = filepath.Join(Home(), ".config")
		}
		return filepath.Join(cfg, "JoyClaw")
	}
}

// JoyClawStateDir is the state directory JoyClaw hands to OpenClaw as
// OPENCLAW_STATE_DIR.
func JoyClawStateDir() string {
	return filepath.Join(JoyClawAppDataDir(), "state")
}

// JoyClawRoot returns the agents root, overridable via DEJA_JOYCLAW_ROOT.
func JoyClawRoot() string {
	if p := strings.TrimSpace(os.Getenv("DEJA_JOYCLAW_ROOT")); p != "" {
		return filepath.Clean(expandTilde(p))
	}
	return filepath.Join(JoyClawStateDir(), "agents")
}

// joyclawTranscript reports whether p is a live pi-v3 transcript directly
// inside an agent's sessions directory: <root>/<agentId>/sessions/<id>.jsonl.
// Sidecar files (sessions.json, checkpoints) and files above or below that
// level are not conversations.
func joyclawTranscript(root, p string) bool {
	if !ingestio.HasExt(p, ".jsonl") {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	return len(parts) == 3 && parts[1] == "sessions"
}

// JoyClawUnderRoot lets the registry claim a changed path for incremental
// ingest, and keeps the JoyClaw prefix out of OpenClaw's Match predicate.
func JoyClawUnderRoot(p string) bool {
	root := filepath.Clean(JoyClawRoot())
	if root == "" || p == "" {
		return false
	}
	return joyclawTranscript(root, p)
}

// JoyClawSidecarFiles lists the sessions.json title index beside JoyClaw's
// transcripts so doctor reports it as store metadata rather than an unread
// transcript.
func JoyClawSidecarFiles() []string {
	root := JoyClawRoot()
	return walkFiles(root, func(p string) bool {
		return !joyclawTranscript(root, p) && filepath.Base(p) == "sessions.json"
	})
}

// JoyClawSessionFiles lists the pi-v3 transcripts of every JoyClaw agent.
func JoyClawSessionFiles() []string {
	root := JoyClawRoot()
	return walkFiles(root, func(p string) bool { return joyclawTranscript(root, p) })
}

// LoadJoyClaw loads every JoyClaw session.
func LoadJoyClaw() []model.Session {
	return parseFiles(JoyClawSessionFiles(), ParseJoyClawFile)
}

// ParseJoyClawFile parses a single JoyClaw transcript.
func ParseJoyClawFile(path string) ([]model.Session, error) {
	return ParseJoyClawFileFromOffset(path, 0)
}

// ParseJoyClawFileFromOffset parses a JoyClaw transcript from a byte offset.
func ParseJoyClawFileFromOffset(path string, offset int64) ([]model.Session, error) {
	return parsePiShaped(path, offset, "joyclaw", joyclawProject(path), true)
}

// joyclawProject attributes a session to its agent id when the header carries
// no cwd; a header cwd takes precedence inside parsePiShaped.
func joyclawProject(path string) string {
	rel, err := filepath.Rel(filepath.Clean(JoyClawRoot()), filepath.Clean(path))
	if err != nil {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) != 3 || parts[0] == "." || parts[0] == ".." {
		return ""
	}
	return "joyclaw-" + parts[0]
}

// underJoyClawState reports whether p sits inside JoyClaw's own state
// directory. OpenClaw's Match uses it to decline the pi-shaped transcripts
// JoyClaw writes under its OPENCLAW_STATE_DIR override.
func underJoyClawState(p string) bool {
	return underJoyClawStateFor(runtime.GOOS, JoyClawStateDir(), p)
}

// underJoyClawStateFor answers underJoyClawState for an explicit host OS and
// state directory, so the Windows comparison is testable from a POSIX runner.
//
// Both sides are canonicalised first — cleaned, leading slashes. On Windows
// the prefix is compared with EqualFold, as the filesystem there does: APPDATA
// hands over C:\Users\X\AppData\Roaming\JoyClaw\state and a hook or a config
// may spell the same directory in another case (c:\users\x\...\joyclaw\STATE),
// and a byte-exact prefix let OpenClaw claim JoyClaw's transcript again. On
// POSIX case stays significant: /JoyClaw and /joyclaw are two directories.
func underJoyClawStateFor(goos, state, p string) bool {
	if state == "" || p == "" {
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
	prefix := canon(state)
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	clean := canon(p)
	if goos == "windows" {
		return len(clean) >= len(prefix) && strings.EqualFold(clean[:len(prefix)], prefix)
	}
	return strings.HasPrefix(clean, prefix)
}

// joyclawOwnsPath reports whether p belongs to JoyClaw's store rather than
// OpenClaw's: inside the state directory JoyClaw hands OpenClaw as
// OPENCLAW_STATE_DIR, or a JoyClaw transcript under the agents root. Every
// OpenClaw surface — transcript match, sidecar list, per-agent SQLite stores —
// asks it first, so one JoyClaw file is never claimed or listed twice.
func joyclawOwnsPath(p string) bool {
	return underJoyClawState(p) || JoyClawUnderRoot(p)
}
