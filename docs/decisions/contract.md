# Contract decisions

How AutoDoc is split into a daemon and its clients, what the API between them promises, and what
a Lua script or a KB type may do through it. Each section says what was decided, why, and where it
lives in the code. [architecture.md](../architecture.md) describes the packages and the module
convention in full; this page records the choices behind them.

## One binary, modes as flags

AutoDoc is one binary, `autodoc`, and each of its modes is a flag: `--serve` is the daemon, `--ui`
the terminal UI, `--gui` the window, `--call` one verb from a shell, `--contracts` the verb
catalog, and the `--check-*` flags validate a file without a UI or a daemon. `app.Main` parses the
flags and runs the mode, and a `main` package only hands it its version.

One binary means one install and one version to match: the UI and the daemon it starts are always
the same build. The window needs cgo, so it is behind the `gui` build tag, and a build without it
answers `--gui` with an error that says how to get one.

In the code: `app/app.go`, `app/gui_off.go`, `cmd/autodoc`

## The daemon's start order

`--serve` starts its parts in a fixed order, and stops them in reverse: bind the socket, open the
store, start every workspace (its indexer and its follower), open the files, then serve RPC. Each
step registers how to undo itself, so a failure part way stops only what started.

- **One daemon per store.** If the socket answers with an AutoDoc serving the same store, the new
  process exits as "already serving". The store also holds a file lock (the lease), so a second
  daemon on another socket cannot serve it either.
- **Clients start it.** `--ui` dials the socket and starts `--serve` when nothing answers, so the
  user never starts the daemon by hand.
- **Local only, no login.** The daemon listens on a unix socket that only its user can reach. It
  serves that user's own files, which the user can already read, so a login would add nothing.

In the code: `app/serve.go`, `app/socket.go`, `core/store/lease.go`, `internal/client`

## The index follows the files

The files are the truth and the index is derived from them. Anything may change a file (an
editor, git, an agent), so the daemon follows each workspace's root rather than expecting to be
told.

- The follower watches the root (a native watch when the filesystem has one, polling otherwise),
  and only then scans it against the index, so a change made during the scan is already in the
  watch stream.
- An event only names a path. The indexer, the store's one writer, reads the file's current state
  and decides: delete a document that is gone or no longer eligible, skip one whose version is
  unchanged, re-index the rest.
- When neither a watch nor polling can be set up, the follower is `degraded`: it rescans the whole
  root every poll interval and retries the setup with backoff. A subtree it cannot read keeps its
  indexed documents and is rescanned until it reads. `index.status` reports which of these is
  happening.

In the code: `core/follow`, `internal/daemon/workspaces.go`

## AutoDoc's own writes take the same path

AutoDoc's editor writes a document with `doc.write`, conditional on the version it read: an empty
version creates the file and never replaces one, and a stale version is a `Conflict`. The write goes
to the filesystem, and the follower picks it up as it would an outside edit, so the engine has one
path from a file to the index.

A write that landed but whose follow-up step failed answers `Committed`, with no version. The
client reads the file and compares; it never sends the write again.

In the code: `core/docs/docs.go`, `rpc/doc.go`

## One RPC API for every client

Every client (the TUI, the GUI, `--call`, the Neovim plugin, agents) speaks one msgpack-RPC API,
and none has a private path. The `rpc` package is a projection of the core packages, with no logic
of its own.

- **Handshake first.** A session says `sys.hello` with a protocol the build serves before any other
  verb answers; a mismatch refuses the session for good. The TUI must match the daemon's protocol
  exactly. A verb arrives at a protocol, and a session below it sees an unknown method.
- **The server only answers.** It never sends a notification or a request, so a
  request/response-only client can use every verb. Clients follow changes by pulling cursors
  (`index.changes`, `sys.events`, `todos.changes`), and an expired cursor tells the client to re-list
  and resume.
- **No order between requests.** The daemon handles each request on its own as it arrives, so two
  requests on one connection may be handled, and answered, in either order. A client that needs
  one done before the next waits for its answer.
- **Error codes say what to do next.** Each code is chosen by the client's next step (say hello,
  re-list the workspaces, read and merge, search lexically), and only a fixed message crosses the
  wire, never an internal error's text.

In the code: `rpc/server.go`, `rpc/errors.go`, `rpc/hello.go`

## Features as modules with verb contracts

A daemon feature is a core package plus a `Module` that declares its verbs, each as a contract
(name, protocol, scope, params, result, errors, event, effect), and its public errors. Everything
else is derived from the contracts: registration and the protocol gate, the event log, error
mapping, `sys.contracts`, `autodoc --contracts`, AGENTS.md's tables and the Lua namespaces. A UI
feature is a `Feature` that sees a narrow `Core`, never the host.

A verb may always answer invalid params, so its contract lists the code without the message. Each
invalid-params message in the error table names the verbs that answer it (exact verb names, or
`domain.*` for a domain every verb of which can), and a filtered catalog (`autodoc --contracts doc.read`,
`search.*`) lists the messages of the verbs it selects and no others. The whole catalog lists every
message, and a guard test holds each name to a registered verb.

A module's public error crosses as its code and its catalog message. An entry may also send its
detail (`PublicError.Detail`): the error's own text after the catalog's, on one line and at most
400 bytes, as `<message>: <detail>`, so a caller told `todos.invalid` learns which value. The code
stays the contract, and the catalog's message stays the prefix, so anything matching on either is
unchanged.

- **An entry sends its detail only when everything its detail can print is the caller's to
  see:** the caller's own input and the module's rules, never a host path the caller didn't give,
  another tenant's data or a secret. That means reading every place that wraps the error, and
  what each `%v` or `%w` after it can print.
- **A filesystem's error wrapped beside it** (an `*fs.PathError` or `*os.LinkError`, which name
  the path they were given) ends the detail where its text begins. A refused task-file write
  sends the file's store-relative name, not the disk's own error.
- **A detail that still names an absolute path is not sent**, so the rule holds against a wrap
  site written after it. A path is found at the detail's start, after a space or a quote, or after
  `(`, `=`, `[`, `:` or `,`. So `todos.exists` for a `todos.move_store` target the caller gave
  as an absolute path crosses as its message alone, though the path is the caller's own.
- **These entries send their detail today:** `todos.invalid`, `todos.stale`, `todos.not_found`,
  `todos.exists`, `mail.no_recipient`, `mail.ambiguous`, `mail.too_large` and `inbox.too_large`.
  `mail.ambiguous` names other scopes' addresses, which its Next already tells the caller to
  choose between, and which `crew.list` shows the caller anyway.

This gives AutoDoc one place per verb instead of a handful of hand-kept copies that drift apart. The
convention itself is described in [architecture.md §4](../architecture.md#4-the-convention).

In the code: `core/module`, `rpc/contracts.go`, `rpc/module.go`, `app/serve.go`, `internal/contractsgen`

## Core packages reach files through vfs

A core package never calls `os` for a file. Every filesystem operation goes through golib's `vfs`,
and a `vfs/local` filesystem is built outside `core/`, where the daemon opens a workspace's root.
This keeps the core testable on an in-memory filesystem, and confines every operation to the root
it was opened on. See [architecture.md §3](../architecture.md#3-dependency-rules).

In the code: `core/docs`, `core/workspace`, `internal/daemon`

## Scripts call the daemon through its contracts

A Lua script reaches every daemon verb as `autodoc.call(verb, params, cb)`, and as generated
functions such as `autodoc.search.query(…, cb)`. The TUI builds the namespaces from the daemon's
`sys.contracts` on each connect, so they are the verbs that daemon offers. Calls are asynchronous:
the verb runs off the UI loop, and `cb(result, err)` runs back on it. A verb of the protocol's own
(`sys.hello`, `sys.shutdown`) is refused before it is sent.

In the code: `tui/scripting.go`, `script`

## Every verb states its effect

Every contract names its effect: `read`, `write` (creates, changes or removes documents and tasks)
or `settings` (the daemon's own configuration). The effect is in `sys.contracts` and
`--contracts`, and it decides which capability a gated script needs to call the verb.

A contract that names none fails a test, so a forgotten classification cannot ship. A verb whose
effect the TUI does not know (an older daemon that does not send it) is refused to every gated
script, whatever it was granted: no grant can be known to cover it.

In the code: `core/module/module.go`, `rpc/contracts.go`, `internal/contractsgen`

## Gated scripts and their capabilities

AutoDoc's embedded scripts and the user's own `lua/*.lua` run ungated. An installed package runs
gated: it declares what it needs as it loads, `autodoc.requires{"workspace.read"}`, and the user is
asked once per script.

- **The grants are the script's own.** A gated script runs in an environment of its own, whose
  `autodoc` is a proxy over the real table. A function looked up through it checks the script's
  grants at the moment it is called. A function the script defines keeps that environment, so its
  grants follow it into callbacks, handlers and keys, with nothing to track at run time.
- **Refuse the call, not the script.** A call without its grant returns `nil, "needs <capability>:
  not granted"`. The script loads and runs what needs nothing, and a grant given later works at once.
- **The capabilities:** `workspace.read`, `workspace.write` and `settings` by the verb's effect;
  `clipboard`; `agents`; and `commands` for anything that runs a command line (`autodoc.run`,
  `ed:run`, and the keys and menu rows a gated script binds).

In the code: `script/gate.go`, `tui/scripting.go`, `tui/luapackages.go`

## Grants are remembered as a yes

The user's answers are kept in the `lua.grants` preference, in the daemon's store. Only an Allow is
kept. A No looks the same as closing the card, pressing Esc or quitting, so remembering it would turn
a dismissal into a permanent refusal; a refused capability is asked about again at the next start.

In the code: `tui/luagate.go`, `tui/prefs.go`

## A grant can be taken back

Go › Agent permissions… (and `:permissions`) lists every capability in `lua.grants`, one row each:
agents (`agent:<codename>`, the editor socket's) first, then plugins' packages, then gated scripts.
Each row says what the capability lets its holder do, in the words of its card. Revoke takes the
row's capability back, and Revoke all everything its holder holds; each asks first. A capability
taken back is gone from the preference at once: its holder's next call that needs it is refused, as
a first call is, and its card asks again. The dialog never grants. A grant is still given only on
the card, at the moment of use, so the user sees what asks for it. While the dialog is open it
follows the preference, so a card answered meanwhile shows in it at once.

A card names its asker as what it is: "the agent zen", "the plugin globe's Lua package", "the Lua
script tools/run.lua".

In the code: `tui/grants.go`, `tui/luagate.go`

## Another program's grants are its own

A program that is not AutoDoc may use AutoDoc's daemon and ask its user for the same capabilities.
Its answers are kept in tables of their own, by that program's name: `product_grant`, one row a
grant, and `product_grant_rev`, the count of the changes made. AutoDoc's own stay in `lua.grants`.

- **By the hello's name.** `grants.list` and `grants.set` read and change the grants of the program
  the session said hello as. No param names a program. A session with no name, one past 64 bytes
  or not plain text (UTF-8 with no NUL, which is what both engines keep), and any name that begins
  `autodoc` have none: both verbs answer "unsupported".
- **A change and its event are of one hello.** A connection may say hello again while a change of its
  own is under way. The name and the token are read once, as one value, when the request comes in.
- **The name partitions; it does not authenticate.** Whatever reaches the daemon's socket can say
  any name, and the socket is the user's own. So a program is kept apart from another that says its
  own name, not from one that says another's.
- **No script can call them.** Both are the protocol's own (audience internal), so a script, gated or
  not, has no binding for either.
- **The count rises by one a change**, whether a row changed or not, in the transaction that makes
  the change. An answer's count says which change it follows, so a client can order its answers.
- **Every change logs `grants.changed`** with the program's name and the caller's token, so another
  window of that program reads its grants again.

A window of such a program keeps a copy of its grants. A grant holds once the daemon has answered
that it is stored, and whoever asked is told then: a grant that could not be saved is not used, and
is not told as the user's no. A revoke holds from the click, before the daemon answers, and one that
could not be saved keeps holding in that window until the user allows it again, or a read shows the
grant gone. Changes go out one at a time, in order, each once: after a failure or a new connection
nothing more is sent until the grants have been read again, since the daemon may have stored what
the answer was lost for, and another window may have changed it since.

A decision is about the store it was made over. When the window reaches a daemon of another store,
the changes that waited are not made there, whoever made them is told so, and a Yes on a question
opened over the first store grants nothing. A No on a plugin's start is refused to the first store
alone too, one still waiting to be stored included: it is neither shown over the second's list nor
sent to it. The second's own answers decide each start again, and the question is asked when it has
none. When another window's change is told and the read that follows fails, the window's copy may
hold what was taken back: nothing is granted and no question is asked until a read answers, and the
read is asked again until one does. A read not answered in five seconds has failed, so a daemon that
hangs is trusted no longer than that. A question that waited behind another is looked at again when
its turn comes: it is not shown while the answers are not known, nor when it has been answered
meanwhile.

In the code: `core/store/grants.go`, `rpc/grants.go`, `tui/productgrants.go`

## Another program runs the UI

A program that is not AutoDoc can run AutoDoc's UI, in a terminal or in a window, with a layout and
features of its own (`app.RunProduct`, `tui.Product`). It is a client of the installed AutoDoc's
daemon and never a daemon itself.

- **The installed AutoDoc names the daemon.** The program is given that binary's path, and asks it
  where the daemon is at every connect. It never reads AutoDoc's config, and holds to its own
  protocol: a daemon that does not serve it is refused, not spoken to in an older one.
- **Its files are its own.** Plugins, scripts, themes, the keymap and `graph.toml` are read from the
  program's config folder, which a gated script may not write. What the UI keeps between runs goes
  in its state folder. Both are absolute paths.
- **AutoDoc's agents and their mail are left out.** Their keys and commands are not in the window.
  What a layout may still name of them stays, and does nothing, so AutoDoc's own views can be used.
- **No update is offered.** The look for a newer AutoDoc, and Update in About, are AutoDoc's.
- **A build's chunkers and formats are not compared with the daemon's**: the daemon is the installed
  AutoDoc's, and a restart would bring the same ones back.
- **A layout must declare three things**: the page, an `Editor` with the id `editor`; `confirm`, the
  card a yes-or-no question is asked in; and `mismatch`, the dialog that says why a daemon refuses
  the program. The rest is the program's choice. A dialog of AutoDoc's it leaves out is never opened,
  the ones of a first run included.
- **A program can take AutoDoc's layout and add to it** (`tui.MainQML`), so that what it shows is
  always what the AutoDoc it was built with can do. Its own text comes with it, in as many languages as
  it has (`Product.Translations`), the names of its own keys and commands too.

Such a program may show a project, a folder that no workspace need hold, beside a KB: the workspace in
use. The program says which folder and which KB was chosen for it, and the window asks at each use, so
the program can move to another project while it runs.

- **The user picks the KB in the workspace picker**, at once, and the program is told, so that it can
  remember the choice for the project. The window starts on that choice, or else on the KB used last,
  or on the first that is ready. A KB that is not the project's choice is said once, by name.
- **To open a file is no choice of KB.** A file of another workspace opens, and is saved, in its own,
  and the KB in use stays.
- **The project's folder is where work starts**: a relative `:open`, a new terminal, a file dialog. A
  file in it that no workspace holds is the project's own, and is opened with no word about that. The
  status line names the project and the KB at all times.
- **A move makes the old project's work stale.** What was asked for it is dropped, also after a move
  back. Open files and terminals stay as they are, and so does what belongs to the connection.
- **Todos shows the KB's store**, and none with no KB. A line open for a write closes as the KB
  changes, and names its store, so a task never lands in the KB before. A store picked over the KB's
  is pinned: it stays, marked, until the KB's is picked or it is gone.

In the code: `app/product.go`, `tui/product.go`, `tui/productrestart.go`, `tui/productproject.go`,
`tui/todos/todos_follow.go`, `tui/installed.go`

## A gated script's files stay in the workspace

A gated script may use `file.*` and every other path verb, but only inside the workspace: reads
inside a served workspace's root, writes inside the current one. The TUI's gate decides that a call
is a gated script's and attaches its bounds, `{within, protect}`, as one parameter past the verb's
own (from protocol 34), replacing anything the script passed. The daemon enforces them.

- **Enforced where the files are reached.** Every served workspace's filesystem is wrapped in a
  guard that checks each name it is given against the request's bounds. A verb added later is
  bounded with nothing to declare. Bounded `file.*` calls are routed into the workspace that holds
  the path, and the unbounded file helpers refuse any call that carries bounds.
- **Checked whole.** The complete path is checked before the operation, its existing part with links
  resolved and the part not yet made appended: it must stay in the root, have no hidden component
  (except AutoDoc's own `.autodoc/`, `.todo-list/` and `.autodoc-vars.toml`), and not be one of
  AutoDoc's own folders (the store, the state folder, the config), matched by identity. A file with
  a second hard link is refused, and a folder is never moved, copied or removed.
- **No new roots.** A verb that adds a root or moves where files are written is refused to a bounded
  call, since it would move the bounds themselves.
- The operation then runs through the workspace's own `os.Root`, so it cannot leave the root even
  if something changes after the check. A call without bounds is the user's, unchecked as before.

In the code: `core/fsbounds`, `rpc/bounds.go`, `rpc/files.go`, `rpc/module.go`, `internal/daemon/workspaces.go`, `internal/localfs/localfs.go`

## A workspace's UID says who it is

`workspace.list` and `workspace.add` answer a workspace's `uid`. It is made with the workspace, a rename
keeps it, and no other workspace is ever given it. A name can be changed and then given to another
workspace, and the store can give a deleted workspace's `id` to the next one made.

- **A client binds what it holds to the UID** and shows the name as a label. AutoDoc's window does so for
  each open file, each request under way and the workspace in use. A listing settles them: a file goes with
  its workspace under whatever name, and one whose workspace is gone closes, or becomes a draft when it has
  unsaved text. The event log only has the workspaces listed again.
- **A document is read and written of the workspace that is meant.** A request names the workspace, and
  the name can pass to another before the daemon reads it. So `doc.read`, `doc.write` and their raw twins
  take the `uid` too. The daemon checks it on the workspace it has resolved, and refuses another's as "no
  such workspace" before any work. The window sends it for every open file, has the workspaces listed again
  on that answer, and asks once more: a write that was refused so was never begun.
- **So are a workspace's removal, its settings and its scaffold.** `workspace.remove`, `workspace.configure`
  and `workspace.scaffold` take the `uid`, and the daemon checks it under the lock that keeps every name as
  it is until the change is made. A deletion the user confirmed is of the workspace they were asked about.
- **A workspace without a UID**, which a daemon with no store serves, is known by its name alone.

In the code: `rpc/workspace.go` (`identified`), `rpc/doc.go` (`expected`), `core/workspace/meant.go`, `internal/daemon/view.go`, `tui/workspacerename.go`

## A root holding AutoDoc's own folders

AutoDoc's own folders are its config folder (its Lua, plugins, themes, keymap and config), its state
folder and its data folder (the store). A workspace whose root holds one of them, or lies inside
one (a root of `$HOME`, say, or one under the data folder), is still added and served. It is named:

- `workspace.list` and `workspace.add` answer `autodoc_dirs`, one entry per folder:
  `{dir: config|state|data, relation: holds|inside, path}`. `workspace.add` also answers a short
  `warning`: a script granted the workspace's files could read and write AutoDoc's own files there,
  but for the protected-path list.
- The daemon is told its folders when it starts, each resolved through its symlinks. A root is
  resolved again at every check, since its symlink can change after the add. A folder not made yet
  (the state folder before the first write there) is matched by its cleaned path. Containment is by
  whole path elements: a sibling root, or one that only shares a prefix with a folder, is not
  named.
- `:checkhealth autodoc` warns about each such workspace, naming the folders and the fix (move the
  root, or narrow it). `autodoc --check-workspaces` prints the same report as JSON, exit 1 when a
  workspace is named, 0 when none is, 2 when no daemon serves the store. The window's workspace
  manager badges the row and says why in its pane.

Why warn and not refuse: an existing `$HOME`-rooted workspace must keep working, and the
protected-path list already refuses those files to a gated script. The warning says the root
depends on that list. A gated script can't add a root at all ("No new roots" above).

In the code: `core/workspace/own.go`, `rpc/workspace.go`, `app/serve.go`, `app/checkworkspaces.go`,
`lua/autodoc/health.lua`, `tui/workspace.go`, `tui/settings.go`

## User-only commands

Granting `commands` lets a script run AutoDoc's commands, but never as the user. A catalog entry
marked `UserOnly` runs code, launches a path, fetches and writes without asking, or changes what
scripts may do, and a gated script is refused it however it gets there (`autodoc.run`, `ed:run`, a
key or menu row it bound). The Lua shell, opening a file with the default app and applying a KB
type are user-only.

For the same reason a gated script may not write the two preferences whose value is rights or a
command: `lua.grants` and the agent profiles. Reading them is an ordinary read.

In the code: `tui/feature/catalog.go`, `tui/builtins.go`, `tui/scripting.go`

## Path commands run within the workspace

A catalog entry that opens or saves a path is marked `Path`. Run by a gated script, it takes the
same bounds as the script's `file.*` calls, checked by the daemon: a file opens only if a bounded
read reaches it, a save goes out with write bounds and only for the current workspace, and a link
goes to the browser only as an `http`, `https` or `mailto` address (a `file:` link opens as a file,
within the same bounds). The user's own `:e`, `:w` and dialogs are unbounded.

In the code: `tui/files.go`, `tui/outside.go`, `tui/htmlpane.go`

## Who an invocation acts for

Work that a call starts often runs later: a load or save job, a conflict's re-save, a key pressed
long after it was bound. So who an invocation acts for (the user, or a gated script with the
workspace current when it began) is taken once, when it begins, and carried with all of that work.

- Only the user's own input creates the user's authority. Work that has lost its authority is
  refused, never taken for the user's, and tests make that a panic.
- A queued gated write whose workspace the TUI has left is dropped, not aimed at the new one.

In the code: `tui/authority.go`, `tui/files.go`, `tui/scripting.go`, `script/editor.go`

## Script events

`autodoc.on(event, fn)` lets a script react to the page: `open`, `save`, `mode` and `change`.
Handlers run in the order they were added, as a callback runs, and a failing one is a notification
while the rest still run. `change` waits for a pause after the last edit (300 ms), and a handler's
own edits do not emit it again. A reload drops every handler with its engine.

`grant` is a gated script's own: the user's answer to the card its requires asked for, `{capabilities,
allowed}`, once per card, `allowed` false for Not now and for a card closed unanswered. Only the
handlers that script defined hear it (`Engine.EmitFor`, by the handler's environment), so no script
learns what another was granted; an ungated script, which asks for nothing, never hears it. An agent
that asked through the editor socket hears its answer as crew mail instead (`tui/crewgrant.go`).

In the code: `script/events.go`, `tui/luaevents.go`

## Script keys and menu rows

`autodoc.map` binds a command line to a Normal or Visual chord, or to a letter of the `SPC u` card;
`autodoc.menu` adds a row to the editor's right-click menu or the Plugins menu. A chord reaches the
script through a golib hook that runs only with nothing pending, so counts, operators and `f` keep
their meaning, and golib stays free of Lua. The keys and rows belong to the engine that made them,
and a reload drops them. A gated script's key or row checks `commands` when it runs.

In the code: `tui/luakeys.go`, `tui/feature/menurows.go`, `tui/qml/views/LuaKeys.qml`

## KB types are git repos of files

A KB type is a git repo with a `kbtype.toml` (what the type is, its folders and their purposes, the
workspace settings it proposes) and a `tree/` that is the KB as it is created. Adding a new type,
or changing one, is a push to its repo, not an AutoDoc release.

Nothing in a type runs: its text files are read and copied. Because the URL can be anyone's, a type
is read within limits (text only, 256 KiB a file, 4 MiB and 1,000 files in all, no symlinks, no path
outside `tree/`), and a broken rule fails the whole type. `autodoc --check-kbtype` runs the same
check, for a type's own CI.

In the code: `core/kbtype`, `tui/kbtype.go`, `app/app.go`

## The daemon writes the scaffold, create-only

The app clones the type and plans its files, and the daemon writes them through
`workspace.scaffold`. The verb names a workspace and relative paths, and writes through that
workspace's own rooted filesystem, so no `..` or symlinked folder reaches outside it. Every file is
created exclusively: one that exists is kept, even if it appeared after the plan. It does not ask
what the workspace indexes, so a type's schema file is created under an include that only admits
Markdown.

- At most 64 files a call. A file's refusal is its result, so a failure part way reports what
  landed. Nothing is rolled back, and applying again creates only what is missing.
- The order is fixed: add the workspace, read it back, write the files, then configure, so the
  schema the configure names exists.

In the code: `rpc/scaffold.go`, `internal/daemon/scaffold.go`, `tui/settings.go`

## Choosing a type stages it

Choosing a type in the Add-workspace dialog clones it into a stage. Every choice, and the dialog
opening or closing, invalidates the stage before it, so only the latest choice can be shown or
applied, and a stale one is removed unseen. Add takes the type as staged when it is pressed.

In the code: `tui/kbtype.go`, `tui/settings.go`

## The operations manual is AutoDoc's own

A type supplies `AGENTS.md`, an `ABOUT.md` per folder, templates and its frontmatter types, but
never `KB_OPERATIONS.md`. That file is embedded in AutoDoc and versioned with the build: an apply
writes it when it is missing and replaces a copy that declares an older `autodoc_version`. The
Neovim side reads the same file, so both write one text.

In the code: `agents.go`, `core/kbtype`, `internal/daemon/scaffold.go`
