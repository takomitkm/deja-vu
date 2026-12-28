# Qwen Work session format

## Store and files

Qwen Work (千问办公, `QwenWorkCN` 2.9.1) is a separate desktop product from Qwen Code. It does not use `~/.qwen` and does not install into `~/.qwen/settings.json`. deja reads **three storage generations side by side**; none is dropped.

Two configuration roots are read for the generations that live under the home directory:

- `~/.qwenworkcn` — Qwen Work CN, the Chinese edition.
- `~/.qwenwork` — the global Qwen Work edition (2.1.0 on this machine).

`DEJA_QWENWORK_ROOTS` replaces the root list with a path-list; `DEJA_QWENWORK_ROOT` adds one root for tests and imports.

### gen1 — legacy JSONL transcripts

Earlier builds left Claude Code-shaped JSONL transcripts under `<root>/projects/<slug>/<session-uuid>.jsonl`. Those are still read so older sessions are not lost. The directory name is a mixed storage slug (task workspaces and `-sessions-<hash>-mnt` copies), never an encoded project path. Same-session copies across slugs are deduplicated by `sessionId` in the index.

### gen2 — flash-cli qwenwork.db (SQLite mirror)

On 2.9.1 the flash-cli engine keeps its own SQLite mirror of the conversations:

```
<root>/.harness/flash-cli/qwenwork/qwenwork.db
```

The older v2 identity tree can hold a copy at `<root>/v2/1/identities/<id>/qwapp/qwenwork.db`. `host-agent-responses.db` and `app-data/host-content.db` beside it are empty host coordination tables (`desk_turns`, `desk_input_admissions`, `session_content_snapshots`), not conversation bodies. `logs/sessions/.../segments/*.jsonl` and `app-data/com.qwenwork.qwoffice/logs/*.jsonl` are runtime diagnostics, also not transcripts.

### gen3 — app-data agents.db (current canonical store)

Newer 2.9.x builds keep the conversations in an Electron app-data SQLite store, outside the home roots:

- `%APPDATA%\QwenWorkCN\data\agents.db` (windows) / `~/Library/Application Support/QwenWorkCN/data/agents.db` (darwin) / `${XDG_CONFIG_HOME:-~/.config}/QwenWorkCN/data/agents.db` (linux), and the same under `QwenWork` for the global edition.
- `DEJA_QWENWORK_APPDATA` replaces the app-data base the two `data` directories are looked up in (tests and imports).

## gen2 SQLite records (qwenwork.db)

`qwenwork.db` is an event-sourced OpenCode-shaped schema:

```sql
session(id, project_id, directory, title, model, time_created, time_updated, ...)
message(id, session_id, time_created, data)
part(id, message_id, session_id, time_created, data)
event(id, aggregate_id, seq, type, data)
```

`message.data` is JSON with `role` (`user`, `assistant`), `time.created` (milliseconds) and, for assistant rows, `modelID`, `providerID`, `tokens`. `part.data` is JSON with `type` (`text`, `reasoning`, `tool`, `step-start`, `step-finish`) and `text` for text and reasoning parts. Only `text` parts become searchable messages; reasoning, tool state and step markers are excluded. `session.title` values matching `New session - <timestamp>` are placeholders and are ignored. Session ids are `ses_…`-prefixed.

## gen3 SQLite records (agents.db)

`agents.db` holds a conversation in three tables:

```sql
chats(id, name, project_id, created_at, updated_at, archived_at, worktree_path, deleted_at, ...)
sub_chats(id, chat_id, session_id, mode, messages, created_at, updated_at, model_level, ext, ...)
messages(id, message_id, chat_id, sub_chat_id, sequence, role, parts, metadata, searchable_text, created_at, updated_at)
```

`chats` is the UI conversation: `name` is the title deja indexes, `created_at`/`updated_at` are **unix seconds**, and `deleted_at`/`archived_at` are the app's own tombstones — chats stamped with either are skipped, and a chat with no messages is skipped too. `sub_chats.session_id` is the SDK session uuid that names the gen1 JSONL file, so a chat whose sub-chat carries one is indexed under that uuid; a chat with zero or several sub-chats (or an empty `session_id`) falls back to its own `chats.id`.

`messages.parts` is an AI SDK v5 UIMessage part array. The vocabulary deja reads:

- `text` — the spoken words; non-blank text parts of one message are joined. A user part that is a `<system…>` envelope or nothing but `@[image:…]` placeholders is harness-injected and skipped.
- `tool-<Name>` — one tool call. `toolName` (or the type suffix) is counted into `tool_calls`, and `state == "output-error"` into `tool_errors`. `tool-Thinking` is the reasoning channel (its `input.text`), not a call the agent made, so it is neither counted nor indexed.
- `data-image`, `artifact`, `step-start` and unknown types stay silent: no searchable text and no tool count.

`metadata.modelId` records the model per message; the last non-empty one across the session wins (`unknown` is the store's placeholder and is ignored). `worktree_path` is Qwen Work's internal task workspace under `.qwenworkcn` for ordinary app chats, so it goes through the same project rule the JSONL reader uses and falls back to the unnamed project rather than exposing the internal slug.

## JSONL records

The JSONL lines are Claude Code-shaped, with `type`, `sessionId`, `timestamp`, `uuid`, `parentUuid`, `cwd`, `message.role` and `message.content` blocks (`text`, `thinking`, `tool_use`, `tool_result`). Qwen Work-specific differences:

- `user` records put the human's original wording in `humanInput.text`; `message.content` wraps it with `<system-reminder>` blocks. When `humanInput` is present it is the human turn; without it a `user` record is a `tool_result` carrier.
- `workspace-directories` (usually the first line) holds `directories[]`; entry 0 is a temporary workspace under `.qwenworkcn`, and the first entry outside `.qwenworkcn`/`.qwenwork` is the user's selected project folder. That directory sets `Project`; the slug folder name is never used.
- `runtime-config`, `active-leaf`, `last-prompt`, `file-history-snapshot` and `attachment` records are skipped.

```json
{"type":"user","sessionId":"synthetic-1","timestamp":"2026-12-20T09:00:00Z","humanInput":{"text":"Fix the retry loop."},"message":{"role":"user","content":[{"type":"text","text":"<system-reminder>context</system-reminder>"}]}}
```

## How the generations fold together

All three readers are registered under the one `qwenwork` harness, as kinds `qwenwork` (JSONL), `qwenwork-db` (qwenwork.db) and `qwenwork-agents` (agents.db). The matchers do not claim each other's files: the JSONL matcher is rooted under `projects/`, `qwenwork-db` matches `qwenwork.db` under a configured root, and `qwenwork-agents` matches `agents.db` sitting directly in one of the two app-data `data` directories.

Where a conversation arrives under one id from more than one generation, the index folds the copies: the gen1 JSONL file is named after the session uuid that agents.db stores as `sub_chats.session_id`, so those pairs share the key `qwenwork:<uuid>` and agents.db owns the row (the newer, complete copy), with the JSONL recorded as a copy beside it. qwenwork.db's `ses_…` ids do not meet the other generations' ids (its nine session directories match nine of the fifteen worktree paths recorded in agents.db, under different keys), so a gen2 row keeps its own key rather than being merged away. Keeping all three is deliberate: no generation is dropped, and a generation whose ids do not meet the others is still searchable on its own.

## Wiring

- **MCP, auto-recall, skills, commands, resume, handoff:** not wired on Qwen Work CN 2.9.1. No hook, MCP config or CLI resume entry point was verified on this installation; installing into `~/.qwen/settings.json` would modify Qwen Code instead.
- The reader is registered as harness `qwenwork`, separate from `qwen` (Qwen Code), so searches and stats can tell the two products apart.

## Known quirks and drift

- Both SQLite stores are live while the app runs; deja reads them through `sqlite3 -readonly`.
- Real-machine counts on this install (2026-12-27): 3 legacy JSONL files; 9 qwenwork.db sessions (23 messages); 15 agents.db chats, 14 of them holding messages (28 messages across 14 chats; one chat with none is skipped). The three JSONL files' uuids equal three agents.db sub-chat session ids, so the loaded set folds to 23 distinct keys from 26 parsed sessions.
- On this machine every real qwenwork.db title is the `New session - <timestamp>` placeholder; agents.db chats carry real titles.
- `host-agent-responses.db`, `app-data/host-content.db` and the daily log JSONLs are not conversation stores.
- A JSONL line can be truncated while being written; malformed lines are skipped.

**Last verified:** 2026-12-27
