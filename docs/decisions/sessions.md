# Session decisions

A session is the agents and terminals somebody works with, kept together. These are the decisions
behind the process that holds one, so that it can go on when the window is closed or crashes.

On Linux and Windows a window opens in a session unless it is told not to (On by default, at the end).
Without one, agents and terminals belong to the window, and end with it.

## A session's terminals live in a process of their own

Decided 2026-12-31. A window that ends, for whatever reason, took every agent with it, in the middle
of what they did. So each session gets one process, `autodoc --session-host <id>`: the same binary,
with no page, no index and no plugins. It holds the pseudo-terminals and their screens. A window
attaches to it, shows them, and can go away.

- **One process for each session,** not one for all: a crash, or running out of memory, stays in the
  session where it happened. Where systemd runs, each process is in a scope of its own, since the
  system may end a whole memory group at once, and a process started from a window is in the
  window's. Where systemd doesn't answer or refuses, the process is started without
  one, and its log says so.
- **It starts with a clean environment,** a short list of names. The window may have been started from
  an agent's shell, and the process would keep that agent's credentials for days. A program's
  environment comes with the plan to start it, and is the program's alone.
- **It works in a folder of its own,** as Windows lets nobody delete a folder that a process works in.
- **Its socket is this user's alone,** by `internal/ipc`, as the daemon's.
- **It ends** when the user ends the session, with every program in it; and by itself when it holds
  no program that runs and no window has been there for a while. It ends after its programs, also after
  one that was closed a moment before and ignores the hang-up: that one is killed after two seconds,
  and only the process that hung it up can do it. Nothing else ends it: not a window
  that goes, not a word it doesn't understand, not a moment without file handles.
- **Nothing that a program printed is stored,** nor written to the log.

In the code: `internal/sessionhost` (`start.go`, `host.go`), `internal/proctree` (`Apart`), `app/sessionhost.go`.

## One window at a time has a session

Decided 2026-12-31. Two windows of different sizes can't both show a program that draws the whole
screen. So a session has one window. Another one is told that it is busy, and can take it over.

- **A takeover asks the old window to let go,** and waits up to two seconds for its answer, so that
  what it had begun is over. One that hangs is cut off, and the new window is told that it didn't answer.
- **From the moment it is asked, nothing more is taken from the old window,** and it is sent no more.
  What it had typed before may still wait for a program that doesn't read, as type-ahead does. What a window may do hangs on its connection, looked at when each order is taken, not on
  something that it says about itself.
- **A program started for a window that has just lost the session** is hung up again, and never was
  the session's.

In the code: `attach`, `release` and `holding` in `internal/sessionhost/host.go`.

## What a window shows is the host's screen

Decided 2026-12-31. The host reads every program always, watched or not, and keeps its screen. A
window gets that screen once, and then the bytes that follow it.

- **The cut is between two bytes:** the screen and the feed to the window change under one lock, so no
  byte is missing or there twice. A new size goes the same way, in its place among the output.
- **The host answers a program's questions** about its terminal, once, with a window or without.
- **A slow window holds up nobody.** What waits for it is bounded. Past that it is given up for the
  screen as it is when the window can take it.
- **One terminal holds up no other.** Terminals are sent in turn. Drawing a long scrollback, or
  breaking its lines anew, takes a while: each terminal has a worker for that, and nothing that
  belongs to all of them waits for it. Before, with four programs that print without rest and a
  screen drawn anew five times a second, a key took 0.4 s to come back; now it takes 2 ms.
- **What is typed waits in a queue for each program,** so that one that doesn't read holds up nobody.

In the code: `held`, `errands`, `feed` and `inputQueue` in `internal/sessionhost/terminal.go`, `sender.go`.

## The host keeps the session's crew scope

Decided 2026-12-31. The daemon ends every agent's session when the scope's host is gone. So the
session's process is the host, not the window, and it [keeps the scope](crew.md#a-kept-scope).

- **It claims once, and from then on only renews.** A claim after a daemon was away would take back
  what the user let go meanwhile. A renewal is refused then, and the crew is lost to the session until
  the user says otherwise. The programs run on.
- **The run token never leaves it.** A window asks it to register an agent or to end one, and it puts
  the scope, the token and the epoch in front. It passes on no other verb.
- **An agent's session ends with its program,** a window there or not. One that was registered for a
  window that went before it started the program is ended too, also when the registration's answer was lost.
- **A daemon that is older, or serves another store, is waited out:** it refuses everything of a kept
  scope, which says nothing about who owns it.
- **It starts no daemon.** It uses one that answers.
- **An agent's own server is its to run,** a Codex agent's app-server: started before the agent, in the
  agent's environment, and ended with it, as a window does for its own agents (`internal/agentserver`).

In the code: `internal/sessionhost/keeper.go`, `hostcrew.go`, `app/sessionhost.go`

## An agent's way to the page

Decided 2027-01-01. An agent is told once, as it starts, where the page is and by which token it is
known there. Both were the window's, so an agent that outlived its window had lost the page and the
terminal: nobody listened at the address, and the next window didn't know the token. Now the session's
process serves the address, `<state>/session/<id>.ed` (on Windows a named pipe), for as long as it
lives, and asks the window that is attached.

- **The process knows an agent by its token,** which comes with the plan to start it, and is kept in
  memory alone. A window is told the agent's name and the call, never the token. An agent that has ended
  is known no more, and its calls that wait are over. The window is told so, and from when it has heard, a
  card that is open for one can't say yes; a yes that crosses that word on its way still acts. Each start
  has a token of its own, known from just before its program starts. A Codex agent's token file is written
  only as its program is about to start: one that turns out to run already reads the file as it is.
- **It is known there alone.** The window's own socket, `<state>/editor/<pid>.sock`, refuses a token that
  the session's process was given, also once the agent has ended, or that process has. It is for the agents
  of a window without a session, and of a session whose process is older and serves no address.
- **What may wait is bounded,** 32 calls of one agent and 4 MiB a call, since this process holds all the
  agents. Params that are bytes, or no UTF-8, are refused, as they would reach the page changed.
- **The window decides,** as at its own socket: the same verbs, the same grants, the same cards.
- **With no window, an agent hears that at once,** with a code of its own (-32099). It hears the same of
  a call that waited while the window changed, and that what had begun may have been done.
- **From the moment another window takes the session, nothing more is done for an agent in the old one:**
  a card that is open there can't say yes any more, nor does the old window's own socket answer.
- **Older and newer versions go together.** A window says at its hello that it answers agents, and the
  process says where its address is; who says nothing is treated as before. So an agent that an older
  version started has to be started once more, and the refusal says so.

In the code: `internal/sessionhost/editor.go`, `tui/worksession.go` (`run`), `tui/editorsocket.go` (`sessionEdit`)

## Terminals live on as agents do

Decided 2026-12-31. A shell tab's program runs in the session's process as well, so a build or a server
started there goes on without the window. The next window says how many there are, and gives them their
tabs when the terminal panel is opened: it doesn't open by itself. A Lua shell is a part of the window,
and ends with it.

In the code: `tui/terminal.go` (`rejoin`), `tui/worksession.go`

## While no window is there

Decided 2026-12-31. An agent that works on without a window must still hear of its mail and its tasks.
So the session's process takes both then: the crew's fallback jobs, a line that says mail waits, and the
tasks assigned to its agents from outside.

A fallback job is the session's until it is reported done, whoever was given it. When its holder goes, a
window that quit or lost the session, whoever asks next is given it as it was. Nothing is typed twice: a
record is written before the first key, and window and session read the same records. A job that was begun
and never ended is reported as unknown, and the user is given its text. Before a kept job is handed out the
daemon is asked whether the scope is still the session's; one that was let go gives nothing.

- **By the window's own code,** over a core that shows nothing. An agent is told the same, by the same
  rules, whoever tells it, and there is one set of rules to keep right.
- **Text is typed as one paste,** only into an agent that has started and whose program takes a paste.
  Nothing in it can end the paste or act as a key.
- **Enter is pressed only when the agent's prompts are reported and none shows.** What can't be found out
  counts as a prompt that shows. The line then stays typed, for the user's Enter.
- **Not beside a window.** It begins three seconds after the last one went, so a restart needs none of
  it, and takes nothing new once one comes. What it had begun, it finishes: a job is handed out once, and
  the records of what was typed and read are the window's, so nothing is said twice.
- **The end of a session** waits two seconds at most for what was begun.

In the code: `tui/crew/background.go`, `internal/sessionhost/alone.go`

## What is kept of a session

Decided 2026-12-31. The daemon's store keeps each session, on both engines: its name, its workspace,
when a window was there last, how it ended, and what was open in it. The session's process holds the
session; the row is what is known of it, also after it ended.

- **What happened is a list of events:** made, a window came or went, an agent or a terminal started or
  ended, the end and why. Never what a program printed, nor its environment, nor a credential.
- **The session's process numbers its events,** and keeps them in a file of its own until the daemon has
  them. The daemon keeps each number once, so one that is sent again is not there twice. The highest one
  taken is the session's own, and stays when old events go, so none of them comes back.
- **Each process has an id of its own,** and is one session. When a session's process has gone and its window
  starts another, that is a new session, with its own history; the old one is over. An id is never used
  again.
- **The file belongs to one store,** the first whose daemon it is sent to, and names it. What a process that
  is gone had not sent waits for that store's daemon, and is sent to no other.
- **Only the daemon writes to the store.** The process sends, as every client does.
- **A session is lost** when its process is known to be dead and never said that it ended: another boot,
  or no such process. One that was taken for lost and speaks is live again.
- **An empty session is not kept.** The daemon hears of one once something ran in it, a file was open, or the
  user named it. So the list holds what somebody may look for.
- **Two of one name are told apart** by a number: a name is made from the minute, and `autodoc session` takes
  names.
- **The name is the user's.** It is made from the workspace and the time, and a report never changes it.
- **Sessions are kept for good, events for as long as `[sessions] keep_events` says,** 90 days unless it is
  set. A live session's events never go.

In the code: `core/store/worksessions.go`, `core/worksession`, scripts 000039

## At the start, and at the end

Decided 2026-12-31. A session is mentioned only when there is something to decide.

- **At the start,** when a session is live: the live ones and *A new session*. With none live, a new one
  is made and nothing is asked. A window told which one (`--session`, `--new`) doesn't ask either.
- **At the end,** when something runs in it: *Keep it live*, *End it* or *Cancel*, with what runs in words.
  *Keep it live* is the button under Enter, so that nothing is lost by accident. When nothing runs, the
  session ends with the window, without a question.
- **A window that can't ask keeps the session live:** one that the system ends, one that crashes, one that
  restarts for an update.
- **Unsaved text is asked about first,** as ever. A session never keeps it.

In the code: `quitSession` in `tui/worksession.go`

## The list of sessions

Decided 2026-12-31. *Go › Sessions…* (`:sessions`, `SPC S`) lists the live sessions first, then those that are
over, with the last of what happened in the one under the cursor.

- **Open** starts AutoDoc again in the chosen session, in this one's place. The session that is left goes
  on when something runs in it, and ends when nothing does. A program that starts anew holds nothing of
  the session it left: no tab, no scope and no credential.
- **An update's restart** goes back to the window's own session the same way, whatever the arguments were
  (`AUTODOC_SESSION_NEXT`, read once and passed to no program).
- **Rename** is for any session; **End** stops a live one's agents and terminals, asked first.
- **The status line** says the session's name, always.
- **From a terminal:** `autodoc --ui --session <name>` goes back to a live session, and `--new` starts one.

In the code: `tui/sessionlist.go`, `app/relaunch.go`, `sessionFlags` in `app/sessioncli.go`

## What is open in a session

Decided 2026-12-31. A session keeps which files are open in it, which one is shown, and which agents run,
by name, within five seconds of a change. It keeps no text: unsaved text is asked about, or recovered, as
ever.

- **A window that comes to a live session** finds its files open, and the terminal panel when that was open
  on a shell of the session's. The keyboard stays where it is. A shell whose panel is closed is told
  of.
- **A session that is over** is opened again as a new one, asked first: with its files, and its agents
  started anew or not. An agent's program ended with the old session and starts anew, in the folder it had when
  that is free; whether it goes on with an earlier conversation is its own matter (Claude Code's `--continue`
  does). One whose profile is gone is named, and not started.

In the code: `tui/sessionlayout.go`

## On by default

Decided 2026-12-31. On Linux and Windows a window opens in a session unless `[sessions] enabled = false`
says otherwise. On macOS it does so only with `enabled = true`: nobody has tried sessions by hand there yet,
and the default changes once somebody has. Until something runs, nothing of a session is seen but its name
in the status line. The flags `--new` and `--session` are for one start, whatever the setting is. Another
program built on AutoDoc's window decides for itself ([Another program's sessions](#another-programs-sessions)).

- **An agent keeps its folder and its address from one session to the next.** The session's process claims a
  crew scope as a window does: the oldest one listed that is free, else a new one, which it lists. It keeps
  it for life. So an agent's trust, settings and earlier conversations are where they were, and two sessions
  at once have two. The id still names the session, and only that.
- **A window that can't have a session goes on without one.** Its process is started before the window shows.
  When it can't be, the user is told why, once, and agents and terminals are the window's.
  This is for the start only. When the process dies later, the next terminal or agent starts it again; while
  that fails, the window can open none, and doesn't fall back to its own.

## Another program's sessions

Decided 2027-01-01. A program that [runs AutoDoc's UI](contract.md#another-program-runs-the-ui) may have
sessions of its own (`tui.Product.Sessions`). Without it, its terminals are its window's.

- **The session's process is the program's own binary**, in its own state folder. Window and process speak a
  protocol of their own, and AutoDoc is updated apart from the program.
- **It starts no daemon.** It asks the installed AutoDoc where one is, and less often the longer none answers.
  What happens in the session is kept in a file until then.
- **It needs no crew.** A program without agents claims no scope, so AutoDoc's windows list none of it. Its
  window attaches by itself, with a daemon or without one.
- **A session is in a folder**, the project's. It has its name from that and the time, and is listed by it.
  Each program lists its own sessions only.
- **A window that starts again in another session is told the folder too**, so the program opens the right
  project, whatever its arguments say, and with the daemon away. When the folder is gone, the user is told,
  and the session's terminals are there all the same.
- **A program may give each folder a session of its own** (`Core.ProjectSession`): its window then leaves for
  the one that is live there, or a new one, when the user opens another folder.

In the code: `app/productsession.go`, `workSession` in `tui/product.go`, `attachSession` in `tui/worksession.go`
