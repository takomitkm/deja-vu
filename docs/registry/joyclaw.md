# JoyClaw

- **ID**: `joyclaw`
- **Store**: `%APPDATA%\JoyClaw\state\agents\<agentId>\sessions\<sessionId>.jsonl` on Windows — Electron userData's `state` directory, which JoyClaw sets as `OPENCLAW_STATE_DIR` (macOS: `~/Library/Application Support/JoyClaw/state/agents/`, Linux: `~/.config/JoyClaw/state/agents/`)
- **Read override**: `DEJA_JOYCLAW_ROOT` replaces the `agents` root
- **Format**: pi-family v3 session JSONL
- **Needs**: nothing

JoyClaw 0.2.1 is an Electron desktop client that bundles `openclaw@2026.4.15` and
`@mariozechner/pi-coding-agent@0.66.1`. Despite being OpenClaw-driven, it does
not write OpenClaw's Claude-shaped transcripts: it points `OPENCLAW_STATE_DIR` at
its own `state/` directory, where the pi SessionManager writes v3 JSONL files.
The path is what separates the two stores — JoyClaw's transcripts under
`JoyClaw/state/agents` belong to `joyclaw`, and OpenClaw's under
`~/.openclaw/agents` (or an explicit `OPENCLAW_STATE_DIR`) belong to `openclaw`.
The pi-family envelope is shared, so `internal/sources/joyclaw.go` reuses
`parsePiShaped` and only supplies the root, name and path exclusivity.

Each session file opens with a `session` header (`version`, `id`, `timestamp`,
`cwd`, optional `parentSession`), then typed entries linked by `id`/`parentId`:
`message` entries carrying `{role, content}` (content blocks `thinking`, `text`,
`image`, and `toolCall` with an object `arguments`), top-level `toolResult`
messages (`toolCallId`, `toolName`, `content`, `isError`, `timestamp`, optional
`details`), and metadata entries `model_change(provider, modelId)`,
`session_info(name)`, `compaction(summary, firstKeptEntryId, tokensBefore,
details)`, `branch_summary`, `thinking_level_change`, `label`, `custom_message`
and `reset_boundary`. A `sessions.json` index in the same directory maps session
keys to `{sessionId, displayName, ...}`; it is store metadata, not a transcript.

deja reads the speech blocks, tool calls and tool results (as `tool-output`),
model changes and compaction/branch summaries. Thinking blocks and image payloads
are not indexed, and `sessions.json` `displayName` / `session_info.name` are not
promoted to `session.Title` by the shared pi reader. `sessions.json` is listed by
`JoyClawSidecarFiles` so doctor does not report it as an unread transcript.

On the verified machine (Windows, 2026-12-27) `state/agents` holds `main`,
`daily-office` and `creative-design`; the latter two each carry a `sessions/`
directory with one real `.jsonl` transcript plus its `sessions.json` index
(`main` has none), and `LoadJoyClaw` reads both transcripts whole (2 sessions,
12 messages) in agreement with the line-by-line message roles. The committed
conformance fixture is fully synthetic and was checked against the pi-family v3
schema attested by the dci-side JoyClaw audit (`lib/convert/joyclaw.mjs`,
`PI_PROFILE` with JoyClaw provider, idArg and toolCallIdPrefix overrides).

**Last verified:** 2026-12-27

## Known quirks and drift

- **Transcripts appear only once a chat has run.** A fresh JoyClaw 0.2.1
  install has agent directories with no `sessions/` at all, and other state
  files (`state/tasks/runs.sqlite`, `state/joyteam.json`, Local Storage
  leveldb) hold no conversation bodies; the directories appear when the agent
  persists a session. The reader is validated on a synthetic pi-v3 fixture and
  on the machine's own transcripts.
- **OpenClaw path collision.** JoyClaw's bundled runtime writes pi-v3 lines
  under an `OPENCLAW_STATE_DIR` override. OpenClaw's own `Match` declines any
  path under `%APPDATA%\JoyClaw\state`, so one transcript is never claimed by
  both harnesses.
- **Tree entries are folded in file order.** `id`/`parentId` form a tree, and
  `compaction`/`branch_summary` name a `firstKeptEntryId`/`fromId`; the shared
  pi reader folds the append-only log in line order and keeps the summary text
  without replaying branch truncation.
- **Title index is not consumed.** `sessions.json` `displayName` and
  `session_info.name` are source fields the parser does not carry into
  `model.Session.Title`.
- **Gateway heartbeat polls are not stripped.** The shared pi reader's heartbeat
  skipping runs only under the `openclaw` harness (`parsePiShaped` sets the
  flag from the harness name, `pi.go` gates `skipHeartbeat` on it), so a
  JoyClaw session would keep an `[OpenClaw heartbeat poll]` turn and its
  silent reply verbatim. Verified against the real store (2026-12-29): neither
  live transcript nor either `sessions.json` index carries a heartbeat line,
  and no `message` has a `provenance` field, so nothing is being dropped today.
  The ack shapes the stripper matches (the `NO_REPLY` prompt since OpenClaw
  2026.10, the `HEARTBEAT_OK` prompt since 2026.7) postdate the bundled
  2026.4.15. Should a future bundle start writing polls, extend the skip to the
  JoyClaw path; the shapes are pinned by `TestOpenClawHeartbeatPollsAreNotTurns`
  and `TestOpenClawHeartbeatOKIsNotATurn`.
