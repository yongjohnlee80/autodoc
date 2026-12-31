-- 000039: work sessions and their history (docs/decisions/sessions.md): the agents and terminals
-- somebody works with, kept together in a process that outlives its windows. Not a crew session,
-- which is one agent's. What a program printed is in neither table, nor any credential.
CREATE TABLE IF NOT EXISTS work_session (
    id            text COLLATE "C" PRIMARY KEY,
    name          text COLLATE "C" NOT NULL,             -- the user's to change
    product       text COLLATE "C" NOT NULL,             -- whose windows open it: autodoc, autocode
    workspace_uid text COLLATE "C" NOT NULL,             -- the workspace it is on now, by its uid, '' for none
    workspace     text COLLATE "C" NOT NULL,             -- and by its name then: a name is used again
    folder        text COLLATE "C" NOT NULL,             -- the project's, for a product that has them
    scope         text COLLATE "C" NOT NULL,             -- its agents' crew scope
    proc          text COLLATE "C" NOT NULL,             -- its process: boot, namespace, pid and start, '' when unknown
    state         text COLLATE "C" NOT NULL,             -- live, ended, or lost: its process went without a word
    created       bigint NOT NULL,          -- times are Unix nanoseconds
    last_attached bigint NOT NULL,          -- a window was there last
    ended         bigint,                   -- when it ended, or was found lost
    why           text COLLATE "C" NOT NULL,
    layout        text COLLATE "C" NOT NULL,             -- what was open and where, as the product writes it: JSON, or ''
    last_event    bigint NOT NULL           -- the highest event number taken, which stays when old events go
);
CREATE INDEX IF NOT EXISTS work_session_by_state ON work_session (product, state, last_attached);

CREATE TABLE IF NOT EXISTS work_session_event (
    session text COLLATE "C" NOT NULL,
    no      bigint NOT NULL,                -- given by the session's process, rising: one sent twice is kept once
    at      bigint NOT NULL,
    what    text COLLATE "C" NOT NULL,                   -- made, attached, detached, agent_started, agent_ended, shell_started, …
    who     text COLLATE "C" NOT NULL,                   -- the agent, '' for the session itself
    detail  text COLLATE "C" NOT NULL,
    PRIMARY KEY (session, no)
);
CREATE INDEX IF NOT EXISTS work_session_event_by_age ON work_session_event (at);
