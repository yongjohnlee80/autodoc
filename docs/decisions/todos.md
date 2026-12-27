# Todo decisions

AutoDoc's daemon owns the `.todo-list` task stores: their format, their rules and every write. This
page records the decisions behind that system: how a store is owned and claimed, how changes are
logged and delivered, how tasks are indexed, how a task's `$NAME/…` refs resolve, and how a task is
handed to an agent. [Chapter 10 of the reference](../reference/10-todo-task-engine.md) describes the
system as a user sees it.

## The daemon owns the todo system

One Go package, `core/todo`, holds the task format and the rules, and the daemon is the only writer.
Every surface is a client of it: the Todos view, `autodoc --call todos.*`, Lua scripts
(`autodoc.todos.*`) and editor plugins. Before this, several tools each carried their own copy of
the rules, and the copies disagreed.

- Every verb names its store first with an `At`: a workspace name, or `{root}` for a project that
  is not a workspace. The store is the root's `todos.set_dir` override, else `<root>/.todo-list`.
- Writes are confined to the writable stores (a workspace's or a registered root's store, and
  overrides), go through `golib/vfs` as atomic renames, and are serialized by one mutex per store.
- Every task carries a `rev`, the hash of its file's bytes. A mutation names the `rev` it saw, and
  a mismatch is refused as `todos.stale` instead of overwriting a newer file or a hand edit.

In the code: `core/todo/doc.go`, `core/todo/manager.go`, `core/todo/module.go`, `lua/autodoc/todos.lua`

## A versioned format without automation

The task format is a schema file per version, `core/todo/formats/v<N>.yaml`, validated by the same
`core/schema` validator as a workspace's frontmatter. A task's `version:` picks its format. What a
schema cannot say (timestamps per status, YAML refusals, quoting and layout) stays in Go.

Task automation (the `automated` status and its fields) is removed. A file that still uses it is
listed as malformed, with that reason, and is never rewritten or deleted. Reading never writes: a
valid file keeps its bytes until a mutation or a refresh changes that task.

In the code: `core/todo/format.go`, `core/todo/formats.go`, `core/todo/formats/v1.yaml`

## Priority: low, medium, high

A task's priority is `low`, `medium` or `high`. `normal` is the legacy spelling of `medium`: the v1
schema declares it as an alias, so a file that has it is valid and reads as `medium`, and the next
write of that task writes `medium`. A refresh never rewrites a file for the spelling alone.

In the code: `core/todo/formats/v1.yaml`, `core/schema`

## Task rules and the daily refresh

The rules are decided once, in `core/todo`:

- any status may move to any status, and the same status is a no-op;
- `completed` stamps `completed_at`, `archived` stamps `archived_at`, and the others clear both;
- assigning an `open` task moves it to `in-progress` in the same write, from every surface;
  creating a task with an assignee counts as an assignment;
- a task completed for more than 28 days is archived into `archived/YYYY/MM`;
- relative refs resolve against the KB root only, and absolute refs are written back as variables,
  longest prefix first;
- `errors[]` records refs that do not resolve and unknown `blocked` ids.

Archiving and `errors[]` run in `todos.refresh`. The daemon also refreshes each claimed store once
a day by itself, for as long as it serves. The last run is kept in the store's record, so a restart
neither repeats nor skips a day.

In the code: `core/todo/rules.go`, `core/todo/ops.go`, `core/todo/daily.go`, `app/serve.go`

## A store is claimed by its first write

A store becomes the daemon's at its first write, when it lies at a registered root (an AutoDoc
workspace, or a root added with `todos.register`). The write records the claim and writes the
`.autodoc-owner` marker, as `todos.claim` does. `todos.add` on a registered root with no store yet
creates the store first, so a new workspace's first task needs no other step.

- A read of a registered root's store that does not exist yet answers as an empty store, and writes
  nothing: no scaffold, no claim.
- A store given back with `todos.release` is recorded as released. Writes to it are refused as
  `todos.unclaimed`, and only an explicit `todos.claim` takes it back; a write never does.
- A root no one registered is not writable.

AutoDoc is a standalone product: a user with no other tools creates a workspace and adds, updates
and completes tasks with no claim or setup step.

In the code: `core/todo/manager.go`, `core/todo/ops.go`, `core/todo/journal.go`, `rpc/server.go`

## A pull-based change log

The daemon never pushes, so todo changes are a durable log that clients pull and acknowledge. Every
file change is journaled: a pending row, then the file steps, then the commit with the task's
snapshot, so a row exists if and only if its file change happened. After a crash, recovery settles
each pending row by what is on disk, and a file that changed outside the daemon meanwhile is
recorded as ambiguous, never claimed as the daemon's own work.

- Hand edits are found by comparing files with their snapshots, and are logged as `update` changes,
  never as `assign`. A direct edit of `assignee:` is metadata only and notifies no one.
- A consumer keeps its cursor in the daemon: `todos.changes` returns committed changes after it,
  and `todos.ack` advances it once the consumer has durably handled them.
- A consumer silent for 90 days is unregistered and gets a resync when it returns. A resync is
  delivered at least once: it is answered again until the consumer acknowledges it.
- Rows are pruned only after 30 days, and only once every consumer has acknowledged them.

In the code: `core/todo/journaled.go`, `core/todo/ops.go`, `core/todo/sqlitejournal/journal.go`

## An assignment carries its assigner's scope

Every editor sharing a store reads the same change log, so a bare assignee such as an agent name
could be delivered by every editor that has an agent of that name. The assigner names its scope
instead, an opaque string such as its project, and AutoDoc carries it without reading it.

- `todos.assign` and `todos.add` take an optional `scope` of at most 256 bytes. It is kept on the
  assign change and on the task's snapshot row, and returned by `todos.changes` and in a resync.
- A scope belongs only to the assignment that set the assignee: any other change to the assignee,
  a hand edit included, clears it.
- A consumer that delivers only its own scope's assignments says so with `scoped` on
  `todos.changes`. One that does not is given each scoped assignment without its assignee, so it
  cannot deliver it everywhere. An assignment with no scope keeps its assignee.

In the code: `core/todo/journal.go`, `core/todo/types.go`, `core/todo/ops.go`, `rpc/server.go`

## An assignment says who made it

A window agent takes mail from `user` as the user's own instruction. An assignment the window
forwards must therefore come from whoever really made it, or a peer's `todos.assign` reason would
read as the user's.

- **A verified caller.** `autodoc --call` run inside a crew session (`$AUTODOC_CREW_CONTEXT` set)
  sends that session's credential and store in its `sys.hello` (`crew`). The daemon verifies it
  once, with the crew's own check, and keeps the caller on the connection as `codename@scope`. It
  never keeps, logs or answers the credential. A crew key that doesn't verify (a context the CLI
  couldn't read, a session gone) makes the caller an unverified agent, never the user. A hello with
  no crew key (a window, Neovim, a shell with no crew context, any client before protocol 48) is the
  user's surface, as before.
- **The change records it.** An assign change (`todos.assign`, and `todos.add` with an assignee)
  carries `by`: the caller's `codename@scope`, the unverified marker, or `""` for the user's
  surface. It is kept on the snapshot row as the assigner's scope is, returned by `todos.changes`
  and a resync, and cleared with it when anything else changes the assignee.
- **The forward is the maker's.** The window's feed sends an assignment with `by` `""` as the
  user's mail (`inbox.send`). Any other goes through `inbox.forward`, which names only the change
  (store and seq, or a resync's task). The daemon looks up `by` itself and sends the mail from that
  agent's own profile, so it arrives with the peer marker and a reply reaches the agent. An
  unverified maker, or one no longer in the crew, is sent from `autodoc`, the body opening with a
  line that its maker couldn't be verified. The key is the change's on both paths, so a resend
  never mails twice.

What `by` proves: that a call carrying a crew context was that agent's. What it doesn't: an agent
that unsets `$AUTODOC_CREW_CONTEXT` before `autodoc --call` is taken for the user's shell. Tying a
call to its process (the socket peer's pid against the crew sessions' processes) would close that,
and is left for later.

In the code: `app/call.go`, `rpc/sys.go`, `core/crew/auth.go`, `core/todo/ops.go`,
`core/todo/assignedby.go`, `core/inbox/manager.go`, `core/mail/send.go`, `tui/crewtodos.go`

## An assignment says who it reaches

An assignment's notice goes by mail, sent from the assigner's Neovim to the assignee's bare name.
The daemon resolves that name in the sender's crew scope first. A name that scope has no profile of
reaches the one other scope's profile of it ([one daemon is one crew](crew.md#one-daemon-is-one-crew)).
When no scope has the name, or more than one other scope does, the send is refused and nobody is
told. Without this answer, the assigner never hears of it.

- **The assigner says where it is.** `todos.assign` and `todos.add` take `crew` (protocol 54): the
  assigner's crew scope, as its host holds it (`autovim:<project>`). It is not the assignment's
  `scope`, which is the todo scope and is kept on the change. `crew` is read for the answer alone:
  it routes nothing and is never stored, so it needs no claim, and a wrong one only changes the
  advice.
- **The answer says where it goes.** With `crew`, and an assignee written `agent:<name>`, the
  answer carries `reach`, resolved as a send would be (`mail.Reach`), with nothing sent:
  - `own`: the assigner's project has the agent. Nothing to say.
  - `other`: one other project's, `address` (`name@project`), with a `note` saying so.
  - `none`: no project has an agent of that name. A `warning` says nobody will be told.
  - `ambiguous`: two or more other projects' have it, listed in `candidates`. A `warning` says
    nobody will be told, and to assign one of them by `name@project`.
- **Each surface shows the warning.** Every surface shows the warning and note as given, so every
  client says it the same way. The assignment itself stands either way; the warning comes when it
  is made, never later.
- **What counts.** A profile counts while it is active and its scope isn't gone, whether or not a
  session of it is live now, as for any send. Mail to a stopped agent queues for it, and must not
  go to a namesake elsewhere.
- **No answer to give.** A caller below 54 sends no `crew`, and a session below 54 is refused it.
  An assignee in another form (the user, an AutoDoc window's, an instance's, an address) gets no
  `reach`, and neither does a lookup that fails: the assignment is written already, so the answer
  still carries it.

In the code: `core/mail/send.go` (`Reach`), `core/todo/reach.go`, `core/todo/module.go`,
`app/serve.go` (`assignReach`)

## AutoDoc's own todos view

The TUI and GUI show the todo stores in a native view, reached with `SPC x` or the Todos menu. It
shows one store at a time, its tasks a tab per bucket (Open, In progress, Deferred, Completed,
Archived) and a Variables tab. Active buckets list from the read cache; the Archived tab lists its
months with their counts and decodes a month only when it is opened, since archives grow to
thousands of files.

A write the daemon refuses (a task changed meanwhile, or a create refused as a second file of a
task) reads the store again, so the view never keeps showing a row as it was before the refusal.

In the code: `tui/todos.go`, `tui/todos_status.go`, `tui/todos_vars.go`

## A task's file is written at one path

The daemon moves a task's file between buckets itself, through the store's own documents. A client
can also write a store's files, with `doc.write`, `doc.write_raw` or `file.write`. When such a
write creates a new file in a bucket (or an archive month) and the file's frontmatter `id` matches,
byte for byte, a task that is at another path, the daemon refuses it with a conflict that names the
task and where it is.

The check never blocks the daemon's own moves and restores, nor a save of a task's file at its own
path. It and the create run under the lock the store's own writes take: a move of the task, or
another create of the same id, waits until the create is written or refused, so nothing comes
between the check and the write (`todo.Manager.CreateOnce`).

Why: an editor holding a task's file open after the daemon moved it would otherwise write the task
back into its old bucket, which leaves one task in two files. The editor follows the move itself
(see [editor: A task's file follows its task](editor.md#a-tasks-file-follows-its-task)); this check
catches every other client.

In the code: `core/todo/onepath.go`, `rpc/doc.go`, `rpc/files.go`, `app/serve.go`

## AutoDoc assigns to its own agents, and to another host's through the crew

AutoDoc handles tasks; agents stay with the tool that runs them. The `assignee` field is free-form in
the daemon, and a client checks a name against its own agents. AutoDoc's Assign (`A` in the todos
view) lists the window's own agents, then every other host's live crew agent (`crew.list`: another
scope's live or reconnecting profiles, never an ended one), labelled `codename@project`; two scopes'
agents of one codename are two rows. A window holding no crew scope lists its own agents alone.

- To the window's own agent, the assignee is `autodoc:<codename>`, handed over by the window's agent
  messaging.
- To another host's agent, the assignee is its host's own form, the bare codename, written with the
  window's scope; every Neovim's notifier skips a bare assignee whose change another scope made, so
  the window is the one deliverer. It sends the agent the task as the user's request (`Task:
  <title>`, the task's file, id and instruction) to `codename@scope`, the exact address, keyed by
  the assignment, never rung: queued and woken as any mail, a stopped agent reached by its host's
  fallback, nothing typed into another host's terminal. An agent no wake reaches now stays
  choosable; the notice says it is queued and why.
- Only this choice sends a `Task:` request to another scope as the user. An assignment made
  anywhere else reaches only the window's own agents, as a notice that states the assignment.

An assignee another tool wrote keeps that tool's form.

In the code: `tui/todos_assign.go`, `tui/crewsend.go`, `tui/agentinstances.go`

## Text reaches an agent only as a bracketed paste

A task handed to an agent goes as one bracketed paste, or not at all. To a program that has not
enabled bracketed paste, a paste arrives as keystrokes: its newlines are Enters, and its letters can
answer a select prompt one key at a time. Such a program gets nothing, and the user is told why.

- An agent the delivery has just started is not ready for bracketed pastes yet, so the paste is
  tried again until the program enables them, for at most 10 seconds.
- The same rule covers every text AutoDoc sends a terminal the user did not type, including Lua's
  `autodoc.agents.send`: its refusal is the script's error.

In the code: `tui/agentinstances.go`, `tui/feature/terminalpanel.go`, `tui/luahost_test.go`

## A message to an agent is sent, never left for Enter

Anything the user sends an agent (a todo's assignment, a candidate's audit, a text through Lua's
`autodoc.agents.send` or a command built on it) goes through one agent messaging, and arrives sent
wherever AutoDoc can tell it is safe: the user doesn't press Enter for it. The messaging has two
implementations, tried in order:

- **The doorbell.** When the agent's CLI has a wake channel (Claude's socket, agy's bridge,
  OpenCode's plugin, Codex's app-server), the message is crew mail from `user`
  ([the user's own sends](crew.md#the-users-own-sends)), and the daemon rings the agent's CLI. A
  doorbell that answers it didn't fire leaves nothing sent, and the base takes over. A doorbell whose
  answer is lost is asked again with the same key, never typed, since it may have rung.
- **The base: typed and sent.** Otherwise, or when the doorbell didn't fire, the message is typed
  as one bracketed paste ([above](#text-reaches-an-agent-only-as-a-bracketed-paste)) and Enter
  follows it, after a short gap so the program reads them apart. A notice says the doorbell didn't
  ring, and why.

An Enter can't tell the agent's input from a permission or select prompt the agent is showing, and
an Enter into a permission prompt approves it. So the base presses Enter only into an agent whose
prompts are reported now: `crew.list` says so of its crew session (`prompts_reported`: Claude Code
while its session is live and has started, its endpoint registered; OpenCode and agy while their plugin or bridge says it is alive). And it
shows none: an agent the crew says waits on a prompt gets no Enter. Otherwise the message stays typed, and a notice says why and asks the user to
press Enter there. Codex reports no prompts yet, so a message typed to it is never sent by AutoDoc.

A successful hand-over means the message reached the agent, not that it started on it.

In the code: `tui/agentmessaging.go`, `tui/agentinstances.go`, `tui/todos_assign.go`, `tui/candidate.go`

## Graph-only indexing

A path can be indexed graph-only: its document row, frontmatter and diagnostics, links, relations
and backlinks are kept, and it has no chunks. So it is never a lexical or semantic search hit and
costs no embeddings, while the Todos view and the graph still show its relations. A document's mode
is part of what the indexer compares, so a mode change re-indexes the file though its bytes did not
change, and a document leaving search loses its hits at once.

In the code: `core/index/mode.go`, `core/index/indexer.go`, `internal/daemon/configure.go`

## Which paths are graph-only

A path's mode is decided by the first rule it matches:

1. `exclude`: not indexed at all;
2. a `graph_only` pattern the user added: graph-only;
3. a path in a todo store: graph-only when the workspace's `todo_search` is off, else full;
4. `include`: full.

A todo store is known from the daemon's own store registry, not from a pattern, so the rule follows
`todos.set_dir` overrides wherever the store lives. The `graph_only` list starts with
`**/.todo-list/**`, to catch a store no route has resolved yet; that entry belongs to the todo rule,
so `todo_search` overrides it but never a pattern the user wrote. When the stores change (a store
registered, moved or removed) or `todo_search` is toggled, the affected paths are re-indexed with no
task file changing. The index reads the registry; it never calls into the todo module.

In the code: `internal/daemon/modes.go`, `internal/daemon/workspaces.go`, `core/workspace/spec.go`, `core/store/workspaces.go`

## Tasks stay in search by default

`todo_search` is on unless a workspace turns it off, so a workspace's tasks are in search by
default. Turning it off makes them graph-only: in the graph, out of search. The store keeps the
opt-out, so the schema's default is the product's default.

In the code: `core/store/workspaces.go`, `core/store/configure.go`, `internal/daemon/modes.go`

## Excluded todo stores are reported

An `exclude` pattern still wins over the todo rule, but it no longer fails silently. A workspace
whose excludes keep a todo store out of the index gets an event and a warning at each start, naming
the workspace and the patterns, and its settings offer to index the tasks graph-only instead. When a
file opened by absolute path lies under a workspace's root but is excluded there, the editor names
that workspace and the pattern, and offers to open the workspace's settings.

In the code: `internal/daemon/modes.go`, `rpc/workspace.go`, `tui/workspace.go`, `tui/outside.go`

## Task relations and external links

- `review` is a relation field, so a task's reviews appear in the Todos view and the graph.
- `blocked` is a relation whose key names the store: each task is indexed with the name
  `#todo:<store id>/<task id>`, and a `blocked` id is looked up in its own store, so two stores'
  identical ids never meet. It re-resolves as tasks are added, moved, archived or removed.
- A `$NAME/…` ref keeps its variable, and is expanded to an absolute path. Inside the workspace it
  links to that document; outside it, it is an external link with an absolute target and no
  document. A session below protocol 23 does not see these relations.

In the code: `core/index/mode.go`, `core/index/writer.go`, `core/index/graph.go`, `rpc/graph.go`, `tui/relations.go`

## Tasks are checked by the todo format

A task's frontmatter is the todo format's, not a KB document type's. A file in a store the registry
knows is never checked against the workspace's KB schema. Its diagnostics are the format's own: its
frontmatter validated by its format version's schema, and each entry of its `errors[]` as one
diagnostic. The index and `doc.validate` take the check from the path's mode, so the editor and
`index.documents {diagnosed: true}` agree. `core/index` does not depend on `core/todo`: the app hands
the registry `core/todo.CheckFile`, and the daemon passes it to the index with each store.

In the code: `core/todo/check.go`, `core/index/frontmatter.go`, `internal/daemon/modes.go`, `rpc/doc.go`

## Variables belong to the workspace

A workspace (a KB) owns its variables: a table of name to absolute path. A todo store belongs to
exactly one workspace and reads that workspace's variables, and so does every other document of the
workspace. This keeps one copy of the variables per KB, and lets a document outside any store
resolve `$NAME/…` refs too. `workspace.vars` and `todos.vars` answer the same table, each value with
its source.

In the code: `core/todo/storevars.go`, `core/todo/module.go`, `lua/autodoc/contracts.lua`

## One answer from every route to a store

A store can be reached by several routes: a workspace name, a folder root, an override. Its
variables are computed from the store, never from the route, so every route, and every client,
resolves and writes the same refs. Symbolization, validation and `errors[]` all use that one scope.
`todos.open` still accepts a `kb_root` from older clients and ignores it; a value an older client
recorded is carried over once and then cleared.

In the code: `core/todo/manager.go`, `core/todo/journal.go`, `core/todo/vars.go`

## Where a variable's value comes from

One precedence, first match winning, serves `workspace.vars`, `todos.vars`, indexing and symbolized
writes:

1. this machine's value, a row in the daemon's store: an absolute path that never travels;
2. the KB's file, `<KB root>/.autodoc-vars.toml`, carried by git: relative paths only, resolved
   against the KB root on each machine; an absolute value there is refused and reported;
3. the derived built-ins: `$KB_ROOT`, the workspace root, and `$HOME`, the daemon user's home;
4. a global user variable;
5. the environment.

The file's top-level `machine` list declares names whose value is set per machine: such a name with
no value here is reported to the user, never written into a task's `errors[]`. `$PROJECT_ROOT` is an
ordinary user variable, since the project a KB serves differs per KB and per machine.

In the code: `core/todo/storevars.go`, `app/serve.go`, `core/todo/journal.go`

## Which workspace a store belongs to

A store belongs to the deepest workspace whose root contains it. That is recorded once per store,
so a workspace added later inside it does not move it. A store outside every workspace has no
`$KB_ROOT` until `todos.set_kb` links it, and `todos.set_kb` also moves a store to another workspace.
Adding or removing a workspace re-reads the store registry, and the affected documents re-resolve.

In the code: `core/todo/storevars.go`, `core/todo/manager.go`, `core/todo/types.go`, `internal/daemon/workspaces.go`

## Resolving refs in every document

Every document's `$NAME/target` link or relation resolves with its own workspace's variables, not
the active workspace's, so a file opened beside another workspace keeps its links and graph. Inside
the workspace the target is a workspace document; outside, an external link; an unknown or unset
name stays unresolved and is never read from the workspace root.

- `workspace.of(path)` is the one owner rule: a path in a todo store belongs to its store's
  workspace; any other path to the deepest workspace containing it; otherwise to none, which
  resolves only through `$HOME`, the global variables and the environment.
- A workspace's variables are part of its documents' indexer version, so a variable change
  re-indexes exactly the documents whose refs use it, with no file edited.
- The variables are right from the first pass after a daemon start. The todo system knows a
  workspace's root, and with it the workspace's variables, only while the workspace is served. So
  the daemon opens every stored workspace with its indexer and follower held, reads the todo
  registry again, and only then lets them run. Adding a workspace, and serving one again once its
  root is back, do the same; a workspace that stops or starts opening reads the registry again.
  A document an older build indexed with other variables is re-indexed by its indexer version on
  that first pass, with nothing for the user to do. Before 2026-12-27 the registry was read before
  any workspace was served and not again at a start, so every `$KB_ROOT` link stayed unresolved
  until some other change read it. `TestAfterARestartEveryWorkspaceVariableLinkResolves`
  (`app/varsrestart_test.go`) runs the restart through the daemon's own wiring, and
  `TestAStartReadsTheRegistryBeforeTheFirstPass` (`internal/daemon/varsstart_test.go`) runs it
  in the daemon package.
- So a start, and adding a workspace, wait for that read. A read held up (a variable file on a
  mount that does not answer) holds them up with it, as opening a root on such a mount already
  does.
- The variables the index holds for a workspace and the ones `workspace.vars` answers for it are
  computed in two places. The daemon compares them for every served workspace after each read of
  the registry and, while no read is asked for, every two seconds, so a snapshot no read ever
  corrects (the fault above) is found. A disagreement two comparisons in a row see is logged as a
  warning and a `workspace.vars_disagree` event, and `index.status` names it in `vars_disagree`
  until a comparison agrees again. One seen once is not said: a comparison racing a change (a
  workspace added, or a variable written, while a read was under way) sees it once, and the next
  one agrees. `TestTheGuardSaysASnapshotNoReadCorrected` shows the guard finding the fault.

In the code: `core/index/links.go`, `core/index/mode.go`, `internal/daemon/modes.go`, `internal/daemon/workspaces.go`, `core/todo/storevars.go`

## A root is compared where the disk says it is

The todo system names every store and every workspace root by the path the disk gives it: symlinks
resolved and, on Windows, long names in the disk's own case. A workspace may be configured by
another spelling of the same folder: through a symlink, by a short name, or with the drive letter
in the other case. So the daemon asks the disk once, as it starts a workspace and after its root is
open, where the configured root leads, through the same function the todo system's disk uses. That
spelling is what the workspace's paths are compared with to find their store and their variables,
and to say which exclude patterns keep a store out of the index. It is asked again at every start,
so a link pointed elsewhere is followed from the next one.

- Comparisons stay exact and by whole path segments. Nothing is case-folded: on a disk that tells
  `kb` from `KB`, they are two workspaces.
- The index is given both spellings. A ref under the root as configured or under where it leads is
  the workspace's document; where both hold a ref (a root configured as a link lying inside the
  folder it leads to), the longer spelling decides which document it names. A ref spelled a third
  way is an external link: the index never resolves a ref against the disk.
- The workspace is still listed, guarded and stored under the root as configured.
- The todo system names a workspace's variables by its root as configured. The daemon gives them
  to the workspace under where its root leads too, the spelling its documents are looked up by, so
  a workspace configured through a link resolves its `$KB_ROOT` refs. A restart that finds the link
  pointed elsewhere reads the registry again, before its first pass where it can
  (`TestARetargetedLinkResolvesWhereItLeadsNow`).

In the code: `internal/daemon/todos.go`, `internal/daemon/workspaces.go`, `internal/daemon/modes.go`, `core/index/mode.go`

## Retiring $WORKSPACE

`$WORKSPACE` meant two places: the Neovim plugins used it for the project root, and the daemon for a
store's parent folder. It is retired. It is no longer derived, and is an ordinary name, unresolved
unless someone sets it. The project root is `$PROJECT_ROOT`.

Old `$WORKSPACE/…` refs migrate through `todos.migrate_refs`: a plan lists every such ref and where
its target exists; a person reviews it; apply rewrites exactly the reviewed refs to
`$PROJECT_ROOT/…`, each rewrite journaled. A ref found in both places, or in neither, is never
proposed. Nothing rewrites these refs by itself, because which files exist today cannot tell what a
ref meant.

In the code: `core/todo/vars.go`, `core/todo/migraterefs.go`, `core/todo/cutover.go`, `core/todo/manager.go`

## Migrating store variable files

Variables once lived in a file beside each store and in per-store machine values. The daemon
migrates them once per workspace, as it starts serving and on a workspace's first read:

- a store file's relative values are rebased onto the KB root and written to the KB's file;
- absolute values become this machine's rows, and their names join the KB file's `machine` list;
- the store's file is renamed `.autodoc-vars.toml.migrated` only once every value has a
  destination; a failed write leaves it in place for the next start.

Two stores of one workspace that set a name differently are a conflict: reported, never picked, and
the name answers only to this machine's row meanwhile. A KB-file value, or declaring the name
machine-only, settles it; a machine row alone does not.

In the code: `core/todo/storevars.go`, `core/todo/daily.go`, `core/todo/types.go`

## A list's summary

`todos.list` with `opts.summary` (protocol 50) answers each task without its text: `id`, `status`,
`title`, `due`, `priority`, `assignee`, `tags`, `updated`, `error_count`, `path` and `rev`. The
description, the body and the other fields stay out. That is what an agent reads to pick a task;
it then reads the one it needs with `todos.get`. A store's whole list with every description was
too big for an agent's turn. The default answer is still the whole task. A session below 50 is
refused `summary` rather than sent whole tasks it didn't ask for.

In the code: `core/todo/module.go`, `core/todo/types.go`, `core/todo/module_test.go`

## A CLI call says who runs it

`autodoc --call` sends its pid, its working directory and, when it has one, its agent's mailbox id in
its hello. They go into the session's client token, so a todo event names who caused it.
Inside a crew session it also sends the session's credential, which the daemon verifies and never
keeps (see [An assignment says who made it](#an-assignment-says-who-made-it)).

In the code: `app/call.go`, `rpc/events.go`, `rpc/who_test.go`
