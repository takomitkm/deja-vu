CREATE TABLE chats (
  id TEXT PRIMARY KEY, name TEXT, project_id TEXT, created_at INTEGER, updated_at INTEGER,
  archived_at INTEGER, worktree_path TEXT, deleted_at INTEGER
);
CREATE TABLE sub_chats (
  id TEXT PRIMARY KEY, name TEXT, chat_id TEXT, session_id TEXT, mode TEXT, messages TEXT,
  created_at INTEGER, updated_at INTEGER, model_level TEXT, ext TEXT
);
CREATE TABLE messages (
  id TEXT PRIMARY KEY, message_id TEXT, chat_id TEXT, sub_chat_id TEXT, sequence INTEGER,
  role TEXT, parts TEXT, metadata TEXT, searchable_text TEXT, created_at INTEGER, updated_at INTEGER
);
INSERT INTO chats VALUES ('chat_registry_1','Synthetic registry chat','global',1798079103,1798079300,NULL,'C:/work/demo-app',NULL);
INSERT INTO sub_chats VALUES ('sub_registry_1','run','chat_registry_1','runtime-registry-1','agent','[]',1798079103,1798079300,'','{}');
INSERT INTO messages VALUES ('m_reg_1','msg_reg_1','chat_registry_1','sub_registry_1',1,'user','[{"type":"text","text":"Why does the synthetic registry loop spin?"}]','{}','',1798079105,1798079105);
INSERT INTO messages VALUES ('m_reg_2','msg_reg_2','chat_registry_1','sub_registry_1',2,'assistant','[{"type":"text","text":"Because the registry budget resets."},{"type":"tool-bash","toolName":"bash","state":"output-available"}]','{"modelId":"synthetic-model"}','',1798079110,1798079110);
