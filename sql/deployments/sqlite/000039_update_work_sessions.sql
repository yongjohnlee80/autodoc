-- 000039: work sessions and their history (docs/decisions/sessions.md): the agents and terminals
-- somebody works with, kept together in a process that outlives its windows. Not a crew session,
-- which is one agent's. What a program printed is in neither table, nor any credential.
CREATE TABLE IF NOT EXISTS work_session (
  id            TEXT PRIMARY KEY,
  name          TEXT NOT NULL,             -- the user's to change
  product       TEXT NOT NULL,             -- whose windows open it: autodoc, autocode
  workspace_uid TEXT NOT NULL,             -- the workspace it is on now, by its uid, '' for none
  workspace     TEXT NOT NULL,             -- and by its name then: a name is used again
  folder        TEXT NOT NULL,             -- the project's, for a product that has them
  scope         TEXT NOT NULL,             -- its agents' crew scope
  proc          TEXT NOT NULL,             -- its process: boot, namespace, pid and start, '' when unknown
  state         TEXT NOT NULL,             -- live, ended, or lost: its process went without a word
  created       INTEGER NOT NULL,          -- times are Unix nanoseconds
  last_attached INTEGER NOT NULL,          -- a window was there last
  ended         INTEGER,                   -- when it ended, or was found lost
  why           TEXT NOT NULL,
  layout        TEXT NOT NULL,             -- what was open and where, as the product writes it: JSON, or ''
  last_event    INTEGER NOT NULL           -- the highest event number taken, which stays when old events go
);
CREATE INDEX IF NOT EXISTS work_session_by_state ON work_session (product, state, last_attached);

CREATE TABLE IF NOT EXISTS work_session_event (
  session TEXT NOT NULL,
  no      INTEGER NOT NULL,                -- given by the session's process, rising: one sent twice is kept once
  at      INTEGER NOT NULL,
  what    TEXT NOT NULL,                   -- made, attached, detached, agent_started, agent_ended, shell_started, …
  who     TEXT NOT NULL,                   -- the agent, '' for the session itself
  detail  TEXT NOT NULL,
  PRIMARY KEY (session, no)
);
CREATE INDEX IF NOT EXISTS work_session_event_by_age ON work_session_event (at);
