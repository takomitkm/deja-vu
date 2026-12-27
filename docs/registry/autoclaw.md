# AutoClaw (zwork desktop)

- **ID**: `autoclaw`
- **Store**: `%APPDATA%\AutoClaw\accounts\<account>\runtime\runtime.sqlite`, `%APPDATA%\AutoClaw-official\accounts\<account>\runtime\runtime.sqlite` and `%APPDATA%\AutoClaw-oversea-official\accounts\<account>\runtime\runtime.sqlite` on Windows; `~/Library/Application Support/<channel>/accounts/<account>/runtime/runtime.sqlite` on macOS and `~/.config/<channel>/accounts/<account>/runtime/runtime.sqlite` on Linux. Older builds use `<userData>/runtime/runtime.sqlite`
- **Read overrides**: `DEJA_AUTOCLAW_ROOT` (or `ZWORK_USER_DATA`) replaces the channel list with one user-data root
- **Format**: WAL SQLite — `work_sessions`, `work_runs`, `work_workspace_folders`, and `neutral_session_entries` carrying `neutral-session-entry-v2` JSON envelopes
- **Needs**: nothing extra

AutoClaw (Zhipu's zwork desktop, 2.7.0) writes one SQLite store per account under the Electron user-data root. The same product ships under three channel directory names — `AutoClaw`, `AutoClaw-official` and `AutoClaw-oversea-official` — and all three are scanned under the platform's user-data base (`%APPDATA%` on Windows, `~/Library/Application Support` on macOS, `${XDG_CONFIG_HOME:-~/.config}` on Linux); `%LOCALAPPDATA%\AutoClaw 2` holds only logs. `traces/<sessionId>/transcript-<runId>.jsonl` beside the database holds run traces, not the neutral entry stream.

Each `neutral_session_entries.payload` is `{"schemaVersion":"neutral-session-entry-v2","producer":...,"data":...}`, ordered by `session_seq`. The nine `entry_type` values are `request`, `attachment`, `resource`, `reasoning`, `assistant`, `tool_call`, `tool_result`, `compaction`, and `answer`.

The important quirk is that one assistant turn is materialised as multiple independent rows: a `reasoning` projection, an `assistant` row carrying the `content` blocks and `toolCalls`, and an `answer` projection when the turn finishes the run. Their bodies repeat the assistant's content verbatim. deja folds those projections so each turn stays one assistant message; tool calls are declared by the assistant row, and `tool_result` rows are paired by `toolCallId` to charge failures to the originating call. Orphan results record a failure without inventing a call count. Reasoning blocks are folded too, with their length retained as a token-reasoning estimate.

Session titles come from `work_sessions.title`; the project name comes from `work_workspace_folders.folder_path` or `work_runs.workspace_root`. Deleted rows (`deleted_at` set) are skipped. Because the reader uses the `sqlite3` CLI in read-only mode, WAL sidecars are honoured without modifying the store. A damaged account store is isolated from the other accounts.

The synthetic fixture in [`fixtures/registry/autoclaw/make_runtime.sql`](../../fixtures/registry/autoclaw/make_runtime.sql) builds a small store with projections, a failed tool call, an orphan result, a compaction summary, and a malformed payload.

**Last verified:** 2026-12-27 against zwork 2.7.0
