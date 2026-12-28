# Today CN

- **ID**: `today`
- **Store**: `%APPDATA%\Today CN\IndexedDB\http_today-desktop.localhost_0.indexeddb.leveldb\` — a Chromium IndexedDB database in a LevelDB directory (macOS: `~/Library/Application Support/Today CN/`, Linux: `~/.config/Today CN/`)
- **Read overrides**: `DEJA_TODAY_ROOT` replaces the user-data root
- **Format**: Chromium IndexedDB — LevelDB + snappy + Blink SerializedScriptValue / V8 structured clone
- **Needs**: nothing extra

Today (Today CN desktop, `today-desktop-cn 1.24.0`, AppID `ai.today.desktop.app.cn`) is an Electron app: it keeps its conversations in one Chromium IndexedDB LevelDB directory under its Electron userData directory (`%APPDATA%\Today CN\IndexedDB` on Windows, `~/Library/Application Support/Today CN/IndexedDB` on macOS, `~/.config/Today CN/IndexedDB` elsewhere). The `http_today-desktop.localhost_0.indexeddb.leveldb` database holds `canonicalMessages` plus `conversationState`, `messageSegments`, `conversationCacheMetadata`, `taskSnapshots`, `pendingOutbounds`, `threadSuppressions` and `favoriteItems`; the `.indexeddb.blob` directory holds spilled attachments, not transcripts.

deja reuses the three-layer decoder written for Doubao Desktop (`doubao_leveldb.go`, `doubao_idb.go`): LevelDB SSTables and write-ahead log, Chromium's IDBValue wrapper, and V8's structured-serialization stream. Today's records are recognised by value shape (`role` + `conversationId` + `body.parts`) rather than by Dexie's object-store number, which can drift. Conversations are grouped by `conversationId` and ordered by `segmentOrder`, with `createdAt`/`updatedAt`/`cursor` as tie-breakers.

`body.parts[].messageType` selects the payload inside `content`: `text`, `turn` (`text?: string[]`, `toolCalls[{toolCallId, toolName, status}]`), `file`, `system_event`, `linkPreview`, `tail_bubble`, `idea_recommendation_card`, `message_actions` and `reaction`. Text-bearing parts become messages; decorative parts are counted, never turned into placeholder text. Tool names and error statuses become `ToolCalls` and `ToolErrors`; `messageSegments.hasMoreOlder` counts cached-history gaps.

The source stores no local conversation titles, earlier uncached segment history, tool arguments or results, reasoning, model, cwd, attachment bytes or token usage. Titles shown by deja are derived from the opening user turn. On the verified 1.24.0 store, 76 of 79 conversations had `hasMoreOlder=true` (112 older segments never cached locally). The synthetic fixture in `fixtures/registry/today/` keeps the reader honest.

**Last verified:** 2026-12-27
