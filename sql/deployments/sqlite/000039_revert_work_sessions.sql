-- Undoes 000039_update_work_sessions.sql: both tables go, and every session's history with them. A
-- session that is live goes on: it is a process, not a row.
DROP TABLE IF EXISTS work_session_event;
DROP TABLE IF EXISTS work_session;
