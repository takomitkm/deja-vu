-- Synthetic AutoClaw (zwork 2.7.0) runtime.sqlite fixture.
-- No real conversation text, account identifiers, paths or credentials.
pragma foreign_keys = off;
create table work_sessions (
  session_id text primary key, created_at text, updated_at text,
  title text, draft text default '', deleted_at text, owner_id text, workspace_id text
);
create table work_runs (
  run_id text primary key, session_id text, status text, text text,
  accept_order integer, workspace_root text, created_at text, updated_at text
);
create table work_workspace_folders (
  workspace_id text, folder_path text, is_primary integer, created_at text, updated_at text
);
create table neutral_session_entries (
  session_id text, entry_id text, parent_entry_id text, session_seq integer,
  run_id text, entry_type text, payload text, committed_at text
);

insert into work_sessions values
  ('sess-alpha', '2026-12-01T10:00:00.000Z', '2026-12-01T10:01:30.000Z', 'Synthetic alpha', '', null, 'owner-1', 'ws-1'),
  ('sess-beta',  '2026-12-02T11:00:00.000Z', '2026-12-02T11:00:30.000Z', 'Synthetic beta',  '', null, 'owner-1', 'ws-2'),
  ('sess-gone',  '2026-12-03T12:00:00.000Z', '2026-12-03T12:00:30.000Z', 'Deleted',         '', '2026-12-03T12:01:00.000Z', 'owner-1', 'ws-1');
insert into work_workspace_folders values
  ('ws-1', '/tmp/synthetic/work-alpha', 1, '2026-12-01T10:00:00.000Z', '2026-12-01T10:00:00.000Z'),
  ('ws-2', '/tmp/synthetic/work-beta',  1, '2026-12-02T11:00:00.000Z', '2026-12-02T11:00:00.000Z');
insert into work_runs values
  ('run-a1', 'sess-alpha', 'completed', 'fix synthetic widget', 1, '/tmp/synthetic/work-alpha', '2026-12-01T10:00:00.000Z', '2026-12-01T10:01:30.000Z'),
  ('run-b1', 'sess-beta',  'completed', 'explain synthetic state', 1, '/tmp/synthetic/work-beta', '2026-12-02T11:00:00.000Z', '2026-12-02T11:00:30.000Z');

-- Environment envelope used throughout:
-- {"schemaVersion":"neutral-session-entry-v2","producer":"synthetic","data":...}

-- Session alpha: one complete turn with reasoning, text, tools, a failed tool,
-- an answer projection, and a compaction summary.
insert into neutral_session_entries values
  ('sess-alpha', 'run-a1:request', null, 1, 'run-a1', 'request',
   '{"data":{"text":"fix synthetic widget","effectivePrompt":"fix synthetic widget","model":{"model":"synthetic-model-first"},"thinkingLevel":"high"}}', '2026-12-01T10:00:01.000Z'),

  ('sess-alpha', 'run-a1:attachment:0', 'run-a1:request', 2, 'run-a1', 'attachment',
   '{"data":{"attachment":{"kind":"reference","mediaType":"text/plain","name":"notes.txt","byteLength":12}}}', '2026-12-01T10:00:01.000Z'),

  ('sess-alpha', 'run-a1:resource:revision:1', 'run-a1:attachment:0', 3, 'run-a1', 'resource',
   '{"data":{"kind":"revision","reason":"session_start","skillNames":["synthetic-skill"]}}', '2026-12-01T10:00:01.000Z'),

  ('sess-alpha', 'run-a1:model:step:1:attempt:0:reasoning', 'run-a1:resource:revision:1', 4, 'run-a1', 'reasoning',
   '{"data":{"text":"Inspect the synthetic widget first.","model":{"model":"synthetic-model"},"startedAt":"2026-12-01T10:00:02.000Z"}}', '2026-12-01T10:00:02.000Z'),

  ('sess-alpha', 'run-a1:model:step:1:attempt:0:assistant', 'run-a1:model:step:1:attempt:0:reasoning', 5, 'run-a1', 'assistant',
   '{"data":{"content":[{"type":"reasoning","text":"Inspect the synthetic widget first."},{"type":"text","text":"I will inspect the synthetic widget."}],"text":"I will inspect the synthetic widget.","toolCalls":[{"id":"call-1","name":"exec","input":{"command":"echo synthetic-check"}},{"id":"call-2","name":"read","input":{"path":"widget.go"}}],"model":{"model":"synthetic-model-mid"},"finishReason":"tool-calls","thinkingLevel":"high","usage":{"input":100,"output":20},"startedAt":"2026-12-01T10:00:02.000Z"}}', '2026-12-01T10:00:03.000Z'),

  ('sess-alpha', 'run-a1:tool_call:call-1', 'run-a1:model:step:1:attempt:0:assistant', 6, 'run-a1', 'tool_call',
   '{"data":{"toolCallId":"call-1","toolName":"exec","input":{"command":"echo synthetic-check"}}}', '2026-12-01T10:00:03.000Z'),

  ('sess-alpha', 'run-a1:tool_call:call-2', 'run-a1:tool_call:call-1', 7, 'run-a1', 'tool_call',
   '{"data":{"toolCallId":"call-2","toolName":"read","input":{"path":"widget.go"}}}', '2026-12-01T10:00:03.000Z'),

  ('sess-alpha', 'run-a1:tool_result:call-1', 'run-a1:tool_call:call-1', 8, 'run-a1', 'tool_result',
   '{"data":{"toolCallId":"call-1","toolName":"exec","status":"success","content":"synthetic-check","error":null}}', '2026-12-01T10:00:04.000Z'),

  ('sess-alpha', 'run-a1:tool_result:call-2', 'run-a1:tool_result:call-1', 9, 'run-a1', 'tool_result',
   '{"data":{"toolCallId":"call-2","toolName":"read","status":"error","content":"missing","error":{"code":"not_found","message":"missing"}}}', '2026-12-01T10:00:04.000Z'),

  ('sess-alpha', 'run-a1:model:step:2:attempt:0:reasoning', 'run-a1:tool_result:call-2', 10, 'run-a1', 'reasoning',
   '{"data":{"text":"Summarize the synthetic result.","model":{"model":"synthetic-model"},"startedAt":"2026-12-01T10:00:05.000Z"}}', '2026-12-01T10:00:05.000Z'),

  ('sess-alpha', 'run-a1:model:step:2:attempt:0:assistant', 'run-a1:model:step:2:attempt:0:reasoning', 11, 'run-a1', 'assistant',
   '{"data":{"content":[{"type":"reasoning","text":"Summarize the synthetic result."},{"type":"text","text":"Synthetic widget check complete."}],"text":"Synthetic widget check complete.","toolCalls":[],"model":{"model":"synthetic-model-last"},"finishReason":"stop","usage":{"input":120,"output":30}}}', '2026-12-01T10:00:06.000Z'),

  ('sess-alpha', 'run-a1:answer', 'run-a1:model:step:2:attempt:0:assistant', 12, 'run-a1', 'answer',
   '{"data":{"text":"Synthetic widget check complete.","finishReason":"stop","model":{"model":"synthetic-model"}}}', '2026-12-01T10:00:06.000Z'),

  ('sess-alpha', 'run-a1:compact:synthetic', 'run-a1:answer', 13, 'run-a1', 'compaction',
   '{"data":{"summary":"Synthetic context summary","boundaryId":"run-a1:answer","firstKeptEntryId":"run-a1:request","tokensBefore":150}}', '2026-12-01T10:00:08.000Z');

-- Session beta: string content, an orphan tool_result, and a malformed JSON
-- payload that must not cost the good rows. Its request names no model and
-- its assistant names one, so the model the session keeps is the last one
-- that was non-empty.
insert into neutral_session_entries values
  ('sess-beta', 'run-b1:request', null, 1, 'run-b1', 'request',
   '{"data":{"text":"explain synthetic state","effectivePrompt":"explain synthetic state"}}', '2026-12-02T11:00:01.000Z'),

  ('sess-beta', 'run-b1:model:step:1:attempt:0:assistant', 'run-b1:request', 2, 'run-b1', 'assistant',
   '{"data":{"content":"Synthetic state is deterministic.","text":"Synthetic state is deterministic.","toolCalls":[],"model":{"model":"synthetic-model-beta"}}}', '2026-12-02T11:00:02.000Z'),

  ('sess-beta', 'run-b1:answer', 'run-b1:model:step:1:attempt:0:assistant', 3, 'run-b1', 'answer',
   '{"data":{"text":"Synthetic state is deterministic.","finishReason":"stop"}}', '2026-12-02T11:00:02.000Z'),

  ('sess-beta', 'run-b1:tool_result:orphan', 'run-b1:answer', 4, 'run-b1', 'tool_result',
   '{"data":{"toolCallId":"call-orphan","toolName":"read","status":"error","error":{"code":"missing","message":"orphan result"}}}', '2026-12-02T11:00:03.000Z'),

  ('sess-beta', 'run-b1:broken', 'run-b1:tool_result:orphan', 5, 'run-b1', 'assistant',
   '{not valid json', '2026-12-02T11:00:04.000Z'),

  ('sess-beta', 'run-b1:unknown', 'run-b1:broken', 6, 'run-b1', 'future_type',
   '{"data":{"text":"ignored future entry"}}', '2026-12-02T11:00:05.000Z'),

  ('sess-beta', 'run-b1:answer:2', 'run-b1:unknown', 7, 'run-b1', 'answer',
   '{"data":{"text":"Synthetic state is deterministic.","finishReason":"stop"}}', '2026-12-02T11:00:06.000Z');

-- Duplicate assistant row (same entry_id as seq 11, distinct seq) must fold.
insert into neutral_session_entries values
  ('sess-alpha', 'run-a1:model:step:2:attempt:0:assistant', 'run-a1:answer', 14, 'run-a1', 'assistant',
   '{"data":{"content":"Synthetic widget check complete.","text":"Synthetic widget check complete.","toolCalls":[]}}', '2026-12-01T10:00:09.000Z');
