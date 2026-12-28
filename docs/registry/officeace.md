# OfficeAce

- **ID**: `officeace`
- **Store**: `${OFFICE_CLAW_DATA_DIR:-~/.office-claw}/runtime/data/conversation-events/<sha256(threadId)>/<lo>-<hi>.json` and `thread.json`, with thread metadata in `${OFFICE_CLAW_DATA_DIR:-~/.office-claw}/runtime/data/storage.sqlite` — the per-user layout the app itself resolves. A portable install keeps the same tree under `<install>/data`; on Windows deja auto-discovers it from the `InstallDir` value the app records at `HKCU\Software\OfficeAce\OfficeAce`, and `DEJA_OFFICEACE_ROOT` pointing at that data directory reaches it on every platform. The older `~/.office-claw/data/conversation-events` location is still discovered as a secondary root when it exists.
- **Read overrides**: `DEJA_OFFICEACE_ROOT` points at the `data` directory itself (for a portable install, `<install>/data`); `OFFICE_CLAW_DATA_DIR` replaces the `~/.office-claw` base, whose store is at `runtime/data`. Either override is the whole answer: the registry-derived install candidate is skipped when one is set
- **Quirks**: the portable install lookup is Windows-only — deja reads HKCU `Software\OfficeAce\OfficeAce` `InstallDir` (REG_SZ) with the stdlib registry API and adopts `<install>/data` only when `<install>/data/conversation-events` exists; off Windows, or with the key/value/store missing, discovery degrades to the home-derived roots without an error
- **Format**: JSON arrays of conversation events, sharded by sequence number, plus SQLite `oc_kv_hash` thread metadata
- **Needs**: the `sqlite3` CLI on PATH for title/cwd metadata (messages still index without it)

OfficeAce writes one directory per thread under `<base>/runtime/data/conversation-events/` (base = `${OFFICE_CLAW_DATA_DIR:-~/.office-claw}`), named `sha256(threadId)`. `thread.json` holds `threadId`, `epoch`, `headV`, `activeTurnIds`, `lastTurnId`, `lastTurnStartedAt` and `updatedAt`; event shards named `<lo>-<hi>.json` hold arrays of envelopes:

```json
{"type":"conversation.event","protocolVersion":1,"threadId":"...","turnId":"...",
 "seq":1,"eventId":"...","timestamp":1790000001000,"kind":"turn.started","payload":{...}}
```

`kind` is `turn.started` (payload `content`, `userMessageId`, `clientRequestId`), `agent.message` (payload `type` one of `text`, `system_info`, `tool_use`, `tool_result`, `session_init`, `done`), or `turn.finished` (payload `status`). Assistant `text` arrives as incremental `origin: "stream"` chunks, so deja concatenates them by `seq` within a turn. `system_info.content` is an inner JSON string; `inner.type == "thinking"` with `mergeStrategy: "append"` carries incremental reasoning, which deja concatenates into an assistant message. `tool_use` and `tool_result` share `toolCallId`; deja counts paired calls and indexes result content as `tool-output` messages, leaving orphan calls out. `done.metadata.usage` supplies token totals and `done.metadata.model` / `provider` supplies the model.

`storage.sqlite` beside `conversation-events/` is a WAL database with `oc_kv_hash`, `oc_kv_string`, `oc_kv_zset` and `oc_kv_set`. Thread metadata sits in `oc_kv_hash` rows keyed `office-claw:thread:<threadId>` (`title`, `projectPath`, `createdAt`, `lastActiveAt`, `preferredModel`), read only through `sqlite3 -readonly` to supply title, project, timestamps and a model fallback. SQLite also materialises `office-claw:msg:<id>` rows, but truncates `tool_result.detail`, so the event shards are the authoritative source for bodies.

Shards of a thread share one sequence space, may overlap, and can be read or updated out of order. A change to any shard re-reads the whole session directory, dedupes by `seq` and by `eventId` (either one already seen is the same event), and sorts events by `seq` before folding turns; malformed shards are skipped in isolation.

Observed on OfficeAce 1.13.0 (Electron 45.1.0): 2 sessions, 4 turns, 378 events, 24 paired tool calls, 7,338 characters of incremental thinking, and model `deepseek-v4.1-flash-1017`. No compaction, attachments or thread forks were present. The synthetic fixture in `fixtures/registry/officeace/` contains no real conversation text.

**Last verified:** 2026-12-27
