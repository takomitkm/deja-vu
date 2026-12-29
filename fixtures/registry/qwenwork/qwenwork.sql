CREATE TABLE session (
  id TEXT PRIMARY KEY, project_id TEXT, directory TEXT, title TEXT, model TEXT,
  time_created INTEGER, time_updated INTEGER
);
CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, data TEXT);
CREATE TABLE part (id TEXT PRIMARY KEY, message_id TEXT, session_id TEXT, time_created INTEGER, data TEXT);
INSERT INTO session VALUES ('ses_synthetic_1','global','C:/work/demo-app','New session - 2026-12-24T00:00:00.000Z','{"id":"synthetic-model"}',1798079103050,1798079113856);
INSERT INTO message VALUES ('msg_synth_1','ses_synthetic_1',1798079103145,'{"role":"user","time":{"created":1798079103145}}');
INSERT INTO part VALUES ('prt_synth_1','msg_synth_1','ses_synthetic_1',1798079103152,'{"type":"text","text":"Why does the synthetic retry loop spin?"}');
INSERT INTO part VALUES ('prt_synth_2','msg_synth_1','ses_synthetic_1',1798079103153,'{"type":"reasoning","text":"ignored reasoning"}');
INSERT INTO message VALUES ('msg_synth_2','ses_synthetic_1',1798079103246,'{"role":"assistant","modelID":"synthetic-model","time":{"created":1798079103246}}');
INSERT INTO part VALUES ('prt_synth_3','msg_synth_2','ses_synthetic_1',1798079105654,'{"type":"step-start"}');
INSERT INTO part VALUES ('prt_synth_4','msg_synth_2','ses_synthetic_1',1798079105655,'{"type":"text","text":"Because the retry budget resets."}');
INSERT INTO part VALUES ('prt_synth_5','msg_synth_2','ses_synthetic_1',1798079105656,'{"type":"tool","callID":"c1","tool":"bash","state":{"status":"completed"}}');
