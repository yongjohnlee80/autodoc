# Editor decisions

The decisions behind AutoDoc's editor, in the terminal (`autodoc --ui`) and in the GUI
(`autodoc --gui`): the menu bar's dock, buffers, the Lua shell, moving between widgets, how open
files follow the disk, the views a file can have (HTML, CSV tables), fonts and panels, files
outside every workspace, the usage card, languages, and the documentation site built by AutoDoc's
own export. Each section says what was decided, why, and where the code is.

## The dock of open widgets

The menu bar's right end is a dock: one icon per widget that is open, or that keeps running with
its drawer closed (the terminal's shells, the agents, a plugin card's plugin). The editor's icon is
always there, first. Help is the last menu on the left, so the right end is free for the dock.

- A panel counts as running when one of its terminal tabs runs, or when its own `Alive` check says
  so. One icon per panel; tabs are not listed (the Go-to picker lists them).
- Icons are single Unicode symbols, and each icon's tooltip names its widget.
- While the dock lists more than the editor, the menu bar stays shown even when auto-hide is on, so
  what is running is always visible.

In the code: `tui/dock.go`, `tui/panels.go`, `tui/qml/main.qml`

## Dock clicks hide and show

A click on a dock icon toggles its widget. A shown panel's icon hides it and gives the keyboard
back to the editor; a hidden or closed one's goes there, the same way the Go-to picker does. The
editor's icon hides every shown panel, and its next click shows the same set again.

- Hiding is a window minimize, not a close: the panel stays mounted, its close hook does not run,
  and its state (a GlobeMap's zoom, filter and layout, a terminal's shells) is kept. Its icon is
  dimmed, and flashes briefly as it hides so the eye finds where it went.
- Jumping out of a panel hides it instead of closing it: a GlobeMap node, a Mindmap click and a
  Relations row open their document and hide the panel, so the dock brings it back as it was.
  Every such open gives the editor the keyboard.
- Toggling a hidden panel by its key shows it again.

In the code: `tui/dock.go`, `tui/panels.go`, `tui/globemap_gui.go`, `tui/mindmap_gui.go`, `tui/relations.go`

## A toggle raises a covered panel

Panels and windows can lie over one another, so an open panel isn't always seen. A panel's toggle
(its key, such as SPC x for the todos, its `:` command, Lua action, menu item and dock icon)
decides by whether the panel is seen whole, never by where the keyboard is:

- closed or hidden: shown, in front, with the keyboard;
- open but covered, even by one cell, by a window or panel stacked over it: brought to the front
  with the keyboard, and not hidden;
- open and uncovered: hidden, whether it has the keyboard or not. A panel tiled beside the editor
  hides at the first press.

Covered is golib's `OverlayHost.Covered`: a shown panel or window above it in the stack overlaps it.
An open dialog or a notification over it doesn't count. Every toggle decides by the same coverage
rule (`panelCovered`): the keys, commands, Lua actions and menu items through `togglePanel`, the
dock icon in its own handler (`goDock`).

In the code: `tui/panels.go`, `tui/dock.go`

## Multiple buffers

Several files are open at once as buffers; the editor shows one, the active buffer. The host's
"current file" points at the active buffer, so code that reads the page reads the active buffer.

- Opening asks nothing: a file already open shows its buffer, another file adds a buffer, and the
  buffer left keeps its unsaved edits. Closing a buffer, reloading it or quitting asks about each
  modified buffer in turn.
- A load, a save and its conflict carry the buffer they started for, and land in it whatever is
  active when they finish.
- A buffer that is not shown is edited through a headless editor of its own, which runs the same
  commands the user's keys run.

In the code: `tui/buffers.go`, `tui/files.go`

## Buffers in Lua and the editor socket

Scripts and agents reach every buffer, not only the shown one. `ed` and `autodoc.document()` stay
the active buffer's, so existing scripts keep working. `autodoc.buffers()` lists the buffers in
opening order, and `autodoc.buffer(n)` is an editor object for buffer `n`, shown or not. A call on
it runs as a command does: one batch, one undo step, with the same capability gate as `ed`.

Events name their buffer: `open` is a load, `enter` and `leave` a switch, `close` a close, `save` a
save, and `change` carries `{buffer, revision}`. The editor socket's verbs take an optional buffer
too, the active one by default, so an agent's command gives the result the user's would.

In the code: `script/buffers.go`, `tui/luabuffers.go`, `tui/luaevents.go`, `tui/editorsocket.go`

## Switching buffers

Each surface switches its own way. The terminal has `:b <n|name>`, with Tab completion, and a
Buffers picker that lists each buffer by number and name, `[+]` on a modified one, and previews its
text as it is, unsaved edits included. The GUI shows the buffers as tabs in the editor's title bar.
The terminal shows the same tabs, the same model, on the first row inside the page's frame, under
its title row, as the agent and terminal panels carry theirs (their title row, then their tabs and
`≡`), so the panels read alike (decided 2026-11-12, replacing the title row's left of earlier that
day and the bottom border of 2026-11-07). The title row keeps the file's name, its badges and the
breadcrumb, with `[ Raw | Rendered ]` at its right; the bottom border is plain. In a narrow page
the tabs scroll on their row. A press shows a buffer, its `×` closes it (asking first over unsaved
changes), `+` makes a new one, and `≡` or a right press opens the tab's menu, as in the window. The
row shows with one buffer as with more, as the panels show their strip whatever it holds, so it is
always where it is. A terminal tab is at most 20 cells wide (the window's, 32), so a page holds
several; more scroll between the arrows. `H` and `L` move between them in both.

The shown buffer's tab wears the theme's highlight, bold, as the agent and terminal panels' shown
tab does, in both surfaces, so it stands apart from the others in every theme (decided 2026-11-13).
It used to wear the page's selection colour, which several themes make close to a tab's own, or
the same, so only its weight set it apart.

In the code: `tui/bufferpick.go`, `tui/buffers.go`, `tui/buffertabs.go`, `tui/qml/main.qml`

## A Lua shell in the terminal panel

A terminal tab can run a program inside AutoDoc as well as a child process on a PTY. The first such
program is a Lua shell: `:lua` opens one (`lua`, then `lua 2`, ...), and `:lua <chunk>` runs one
line and shows its values as a notice.

- The shell's own goroutine owns the screen and the line editing (history, arrows, bracketed
  paste); the UI loop owns Lua. They meet only by messages: one chunk in flight at most, keys typed
  meanwhile held in order and applied after the answer. The loop never waits on the shell.
- Every value a chunk returns is written back; an error shows in the problem colour and the shell
  keeps running. A chunk that ends early (an open `for`, a long string) continues on the next line.
- Chunks run with the user's trust and the scripts' deadline, as `lua/*.lua` files do.
- Closing is safe from any goroutine, and a closed shell's queued chunk runs nothing. `:lua-reload`
  moves an open shell onto the new engine.

In the code: `tui/luashell.go`, `tui/feature/terminalpanel.go`, `tui/scripting.go`

## The shell's environment

A shell runs each chunk in an environment of its own: a table whose reads fall back to the engine's
globals and whose writes stay in it, so `x = 1` in one shell is not seen by another shell or by a
loaded script. It holds its own `print`, which writes into the shell, and `ed`, the page. The engine
owns every shell's environment, so a callback made in a shell (a search's answer) still runs and
prints there later. Changing a shared table such as `autodoc` changes it for every script, under
the same trust a script file has.

In the code: `script/eval.go`, `tui/luashell.go`

## Going to a widget by name

The host lists the places the keyboard can go: the editor, every panel in registry order, and each
tab of the terminal and agent panels. The menu bar, dialogs and the status line are not targets;
the menu bar keeps its own ways in (F10, Alt+letter, `SPC m`).

- `:go <name>` goes to one. A name matches exactly first, then as the one target that contains it.
  `:go` alone and `SPC Tab` open a Go-to picker over the list.
- F6 and Shift+F6 step the keyboard through the open targets, wrapping.
- Going never closes: a closed panel opens its own way, an open one takes the keyboard, and a
  hidden one is shown again.
- Lua lists the targets with `autodoc.widgets()` and goes with `autodoc.run("widget.go", name)`,
  a plugin card's panel included.

In the code: `tui/widgets.go`, `tui/dock.go`

## Open files follow the disk

The editor watches the folder of every open buffer's file, natively where the platform can
(inotify, FSEvents) and by polling where it cannot. One watch serves all the buffers in a folder
and ends with the last of them. Each change is checked against the daemon's version of the file:

- the same version (the editor's own save, a touch): nothing;
- a newer version and no unsaved edits: the buffer reloads silently, as one undo step, the cursor
  kept;
- a newer version and unsaved edits: the buffer is badged, and asked keep / reload / overwrite
  when it is next entered or saved, never while it is typed in;
- the file deleted: the buffer stays, badged, and a save creates the file again. A todo task's
  file is the exception: see [A task's file follows its task](#a-tasks-file-follows-its-task).

This keeps the editor honest when an agent or another editor writes the files it has open.
`editor.document` reports a buffer whose file changed or was deleted on disk as `disk: "changed"`
or `disk: "deleted"`.

In the code: `tui/diskwatch.go`, `tui/buffers.go`

### Compare: the disk's text and the buffer's, merged

The question's fourth answer, Compare, merges the two texts in a three-pane view:
the disk's at the left, the buffer's at the right, the result between them. Changes on one side are
taken from it; a conflict is resolved by hand or left, and a conflict left keeps the buffer's own
lines. Apply puts the result in the buffer as one undo step, unsaved, at the disk's version, so the
next save writes over that version, and a disk that moved again since is a conflict again. A disk
holding the buffer's own text has nothing to merge: Compare offers to take its version instead.

The common ancestor is the text the buffer last agreed with on disk: the editor keeps it (`base`)
when the file is read, saved or reloaded, as the editor holds it (LF), up to 4 MiB. Without it (a
draft named under a path, a file gone and made again, a larger file, a restart) the two texts are
merged alone, every difference a conflict. The daemon keeps no file's text at an older version; a
verb reading one (a read at a version, from the store's history) would let a restart keep the
ancestor too, and is left for later.

A window offers Compare as a terminal does. Its merge view is drawn in cells, as every view its
native look does not replace, so its panes are the terminal's editors for now.

In the code: `tui/compare.go`

## A task's file follows its task

A todo store keeps each task in the folder of its status (`open/`, `in-progress/`, `deferred/`,
`completed/`, `archived/<year>/<month>/`). A status change, the assignment of an open task, the
refresh's archiving, or a move by hand moves the task's file. To the disk watch, that is the file
deleted, and the rule above would let a save write it again: a second file of the task, beside the
one that was moved.

So before a buffer whose file is gone is badged deleted, the editor asks where the task is now:

1. by the change log: the window's todo feed reads `todos.changes`, and each move it reads names
   the old path and the new one. The feed also asks for an immediate check of every buffer on a
   path a change moved, rewrote or removed, without waiting for the disk watch;
2. by its id: `todos.get` of the file's name in the store that holds it. This also finds a move
   the log reports only as a hand edit, and works in a window with no todo feed.

A move is its own store's: the feed reads several stores, and the same relative path can be a task's
in two of them, so a move is taken only for the file at its store's path joined with its old path.
And the file a move names is taken only when its own `id` is the task's (the file's name): a stale
move to another file, of another task or of none, is passed over for the lookup by id.

What happens next:

- **moved:** the buffer takes the new path, with its text, cursor and undo kept. With no unsaved
  edits it takes the moved file's text as one undo step, as for a file changed on disk. With
  unsaved edits it keeps them, badged changed on disk, and asks keep / reload / overwrite when it
  is next shown or saved. If the new path is already open in another buffer, a clean buffer closes;
  one with unsaved edits keeps them, and its save is refused.
- **removed** (`todos.get` finds no such task): a clean buffer closes. One with unsaved edits keeps
  them, badged deleted on disk, and its save is refused: a removed task is never written back from
  a buffer.
- **not a task's file**, or the daemon cannot say: the file is deleted, as before.

The daemon backs this up on its side: a client's create of a second file of a task is refused (see
[todos: A task's file is written at one path](todos.md#a-tasks-file-is-written-at-one-path)).

Why: a task must have one file. A second one, in an old bucket, is a task with two statuses, and the
store reports it as a conflict that a person must settle by hand.

In the code: `tui/todomove.go`, `tui/diskwatch.go`, `tui/files.go` (`recheckBuffer`, `writeAs`),
`tui/crewtodos.go`

## HTML files open raw or simplified

Opening an `.html` or `.htm` file asks how: Simplified, its derived text, read-only like any
derived document, or Raw, its own bytes, editable and saved through the daemon. A reload keeps the
way it was opened. The daemon reads and writes the bytes with `doc.read_raw`, `doc.write_raw`,
`file.read_raw` and `file.write_raw`; they reach only formats whose source is text, never a DOCX
or PDF, and versions and conflicts work as for any write.

A raw HTML file's Rendered view is the drawn page itself, in place of the text body: under `--gui`
the UI library's HTML view, in a terminal golib's HTMLView laid out in cells, the file's own bytes
in either, its images from where a page's come from. Ctrl+T flips between the source and the page;
the page scrolls with the usual keys, its links open as the preview's do, and it is never edited:
in a terminal its first editing key opens the source there, at the source's own cursor.

A terminal's page has no cursor, and its bytes carry no source spans, so nothing on it maps to a
place in the source. A find on it counts and marks what the page shows; a term only the source has,
a link's target say, opens the source and is found there. Ctrl+T counts again in the view it shows,
both ways. SPC j follows the first link in the file's source.

In the code: `tui/files.go`, `tui/htmldoc.go`, `tui/notepage.go`, `rpc/server.go`

## The HTML preview pane

File › Preview HTML exports the note in-process and shows it in a pane beside the editor, in the
UI library's HTML view, with no JavaScript. Under `--gui` the view is drawn natively and its text
is selectable. In a terminal it is drawn in cells by golib's HTMLView: Mermaid diagrams
and Vega-Lite charts in cells, code in the theme's syntax colours. It needs no graphics protocol
and no browser on the host, so it works over ssh. An edit exports the note again after a moment of
quiet, and the cursor's block scrolls to the pane's top. A link clicked in it opens a note, a file
or the browser. One menu item, with the view chosen by the backend that runs.

The terminal once showed the page as an image, rendered by a headless browser, and opened the
browser where it couldn't. That needed kitty graphics and Chromium on the host, which an ssh
session rarely has, and the image had no links. The pane replaced it; View › Image previews now
governs only View › Diagram.

In the code: `tui/htmlpane.go`, `tui/htmlpane_cells.go`

## Where a page's stylesheets and images come from

A page's linked stylesheets and images load from a sandboxed root. A workspace file's root is its
workspace's folder, with paths read against the file's own folder, so a set of pages can share an
`../assets` folder inside the workspace. A file outside every workspace has its own folder as the
root, and anything above it is refused rather than fetched by widening the sandbox. AutoDoc says
so once per page; adding the folder as a workspace is how the user grants that trust.

In the code: `tui/htmldoc.go`, `tui/htmlpane.go`

## The rendered view is kept across files

The view the user chose, Raw or Rendered, stays chosen across files. A file with no Rendered view
(a `.sql` buffer, say) is drawn as text while the choice stays, and the next file that has one is
Rendered again with no key pressed.

In the code: `tui/files.go`

## CSV and TSV files as editable tables

A `.csv` or `.tsv` file's Rendered view is an editable table, in the GUI's editor and in the
terminal's, and such a file opens Rendered. Each table buffer has its own table, made when it is
first shown and kept with the buffer, over the editor's own text: an edited cell is written back to
that record's lines only, marks the buffer modified, saves with `:w` and undoes with `u`, in the
table or in Raw. Ctrl+T shows the text. Fields are kept losslessly (quotes, newlines, tabs), and an
untouched commit writes nothing.

In the code: `tui/tabledoc.go`, `tui/htmldoc.go`, `tui/files.go`

## A terminal note's Rendered view

In a terminal, a note's Rendered view is the editor drawing the note itself and editing it in place,
as the window's does. golib's Markdown cell renderer hides the markup and draws the rest in cells:
headings told apart by level, emphasis and links, list bullets and quote bars, tables boxed (a
table too wide for the view pans sideways), code highlighted in its fence's language, frontmatter
and comments hidden. Every Mermaid kind golib draws is drawn as a picture in box-drawing cells, and
Vega-Lite charts are drawn in cells: bars in eighths of a cell, line, point and area charts in
Braille, and a table for the rest of golib's subset. A diagram or chart golib doesn't draw shows
its source, as code. A picture wider than the view pans with `zh` and `zl`, or Shift with the wheel.
An image alone in its paragraph is drawn in place where the terminal draws kitty's graphics, loaded
from the note's folder, and is its alt text elsewhere. A line holding only an image of a diagram
(`.mmd`), a chart (`.chart.json`) or a table (`.csv`) file is drawn as that file would be in a fence,
read from the note's folder as the HTML preview reads it: the diagram or chart as a picture, the
table boxed, its first rows only. A file over 1 MiB is a notice in its place, and a file that isn't
there is the image's alt text. While the note is shown, the folders of its embedded files are
followed as an open file's folder is, so a file rewritten on disk, or written where an embed names
one that wasn't there, is drawn anew with no switch. Any line that is only such an image is drawn, even inside a longer
paragraph; the window draws one only when it is alone in its paragraph.

A note opens Rendered, as a table file does. Ctrl+T flips between the two views of the same text,
the cursor kept, and the choice holds across files. It is the terminal's, in either build (a GUI
build run with `--ui` too); a window keeps its own Rendered view.

In Normal and Visual every block stays rendered: the cursor moves, selects and operates through the
text as drawn, cluster by cluster, and a block drawn with no text of its own (a picture, hidden
frontmatter) is one fold that `j` steps over and an operator takes whole. While text is typed
(Insert or Replace), the block holding the cursor shows its source. Enter continues a list item and
Tab nests it, outside code and tables.

The rest answers as over the text, with no page between:

- **Find** runs over the note's text, as in Raw: its count is the source's, every match is marked,
  and a term only the source has, a link's target say, is found in place.
- **SPC j** follows the link under the cursor.
- The breadcrumb follows the cursor; a right press opens the editor's menu; Ctrl+O and Ctrl+I walk
  the jump list; yank and paste are the editor's.

An HTML file opened Raw keeps its page (see [HTML files open raw or simplified](#html-files-open-raw-or-simplified)).

Until golib's renderer drew everything the page drew, the terminal showed a note's Rendered view as
a read-only page, the note exported and laid out by golib's HTMLView. Its first editing key opened
the text, and its find and links worked on what the page showed. The editor replaced it once, when
the renderer drew tables, Mermaid, Vega-Lite and images, so no reader lost a table or a chart in
between.

In the code: `tui/notepage.go`, `tui/feature/feature.go`, `tui/find.go`, `tui/golink.go`

## The table's clipboard, menu and row numbers

The table shows row numbers and has a right-click menu of its commands. Copies and pastes use one
lossless quoted-TSV form, the same one the file reader parses. Whole rows yanked (`V`, `yy`) paste
as new records; anything else overwrites a block from the cursor's cell. The yank goes to the
editor's own register, so it survives buffer and view switches and Raw sees it too. AutoDoc
notifies when an edit is dropped by a change underneath it, or when a paste is cut off at the
table's edge.

In the code: `tui/tabledoc.go`

## Reading the clipboard in a terminal

The terminal reads the system clipboard as it writes it: through the terminal, by OSC 52, so it
works over ssh and inside tmux (with `set-clipboard on`) where the terminal allows it. A read is
`autodoc.clipboard.read` and the editor's `"+p` and `"*p`. It is on by default (decided 2026-11-07),
as Neovim's OSC 52 paste is. A terminal decides for itself: foot, WezTerm and an iTerm2 that allows
it answer; kitty asks the user each time; GNOME Terminal and a default xterm ignore the query. The
first read such a terminal ignores waits two seconds, then fails (`"timeout"` to a script, the
register's own text to `"+p`), and every read after it that session fails at once, as
`"unsupported"`, with no wait.

In the code: `app/ui.go` (golib's `term.WithClipboardRead`), `tui/scripts.go`

## Fonts, zoom and floating panels

GUI follow-ups that a terminal does not need:

- **Fonts and zoom.** The GUI window changes its cell font, size, prose font and zoom while it runs,
  from Options › Fonts and zoom…, applied at once and kept in the store (`gui.font.cell`,
  `gui.font.size`, `gui.font.prose`, `gui.zoom`). Ctrl+= and Ctrl+- step the zoom, Ctrl+0 resets
  it, and the page's right-click menu has the steps. A terminal draws in its own font, so none of
  this shows there.
- **The menu key.** Shift+F10, and `SPC .` from Normal mode, open the page's right-click menu at
  the cursor.
- **Floating panels.** The drawers move and resize anywhere over the page: a plain drag of a
  drawer's title row moves it and of its side or bottom border resizes it, in a terminal as in a
  window (the terminal reports golib's frame drags, term.WithFrameDrag; a control on the frame, a
  tab or a button, keeps its click); Alt-drag moves one from anywhere in it, Alt-right-drag resizes
  it, and Go › Arrange panel does both by keys. Where one ends is kept as
  percentages of the window (`tui.<panel>.float`), and it opens there from then on; its edge
  preference only says where it first appears. Go › Reset panel layout, or a new edge in
  Preferences, docks it at its edge again. No corner grip is drawn.

In the code: `tui/fonts.go`, `tui/contextmenu.go`, `tui/panelfloat.go`, `tui/panelsize.go`

## The terminal text size

In the GUI, the agent and terminal panels draw their terminal text at a size of their own: a share
of the window's text size, 50% to 150% in steps of 10%, 90% by default, kept in
`tui.agent.text.scale` and chosen in the Fonts dialog. Being a share, it follows zoom. The text is
drawn natively, off the window's cell grid. In the terminal build this does nothing: the host
terminal owns the font.

In the code: `tui/paneltext_gui.go`, `tui/paneltext_tui.go`, `tui/fonts.go`

## Files outside every workspace

AutoDoc opens, edits and saves any local file, not only a workspace's. File › Open file… (`SPC f`)
and File › New file… (`SPC n`) are file dialogs over the local disk; Open document… (`SPC o`) stays
the fast picker over the workspace in use.

- The daemon, not the editor, reads and writes these files, through `file.read`, `file.write` and
  `file.locate`, over the same document layer as workspace files: versions, conflicts, the size
  limit and read-only derived kinds all behave the same. A stale save asks keep / reload /
  overwrite; a second create is a conflict that leaves the file alone.
- A file inside a workspace's root opens as that workspace's file (`file.locate`), and a write to
  it goes through the workspace, so its rules and its index apply at once.
- The `file.*` verbs answer only a local peer on the unix socket. Attached to a remote AutoDoc,
  the menu items say "local files only", because a remote client would otherwise reach any path the
  daemon can read.
- An outside file has an empty workspace and an absolute path. It stays open when the workspace
  changes, and has no search, links, backlinks or frontmatter check; the status line says so.
- The daemon's disk is a tree per volume. On Unix there's one, at `/`. On Windows each drive
  (`C:`) and share (`\\server\share`) is its own tree, opened the first time a path on it is asked
  for, and a file's name in it is its path below that root.

In the code: `rpc/files.go`, `rpc/disks.go`, `app/serve.go`, `tui/outside.go`, `tui/files.go`

## The Relations drawer

`SPC l` opens the Relations drawer: what the open document is connected to, grouped by the edge's
kind and direction (superseded by, supersedes, sources, cited by, amends, amended by, related, the
body's links and backlinks). `d` shows the second ring under each first-ring document, and the
unresolved relations and supersession cycles close the list. Enter opens a row in the editor and
hides the drawer, whose rows then follow the document opened. `SPC j` goes to the link under the
cursor and `SPC b b` back to the previous document; the editor's right-click menu has both. The
Neovim client's drawer groups relations the same way (`autodoc.relations`).

In the code: `tui/relations.go`, `lua/autodoc/relations.lua`

## The GlobeMap in a terminal

A terminal has Relations › GlobeMap too, as a window does. It draws the same map: every document of
the workspace and the links among them, read the same way and placed by the same seeded force
simulation (`f` cycles the links it follows), with each document wearing its group's colour (the
workspace's graph file, as the window's and the Mindmap's). Drawing it differs, because a terminal
has cells, not pixels:

- **Settled, then drawn.** The simulation runs to its end off the loop and the map is drawn once,
  in Braille dots (golib `tui/braille`): two dots a cell across and four down. A window draws it as
  it settles.
- **Colours made legible.** A group's colour is made legible on the page's own background
  (`onGround`), so a colour chosen on a dark window still reads on sepia. Links are muted, a
  supersession is in the theme's warning colour, and any other relation in its accent.
- **A selection, not a pointer.** `h` `j` `k` `l` and the arrows move a selection to the nearest
  document that way, and its name is always shown; the others' names show once few enough are in
  view. `Enter` opens it, as a press on a document does, and hides the panel.
- **Keys.** The window's `l` (legend) is a direction here, so **`g`** (groups) shows or hides the
  legend. `H` `J` `K` `L` and `Shift` with the arrows pan; `+` `-` zoom and `0` fits it again, as in
  a window; the wheel zooms.
- **Clipped links.** Each link is cut to the view's dots before it is drawn, so a map zoomed in
  far, its links running off the view, paints as fast as one fitted. To follow: golib's
  `tui/braille` Line clipping its own segments, so every caller has it.

In the code: `tui/globemap.go`, `tui/globemap_cells.go`, `tui/relationviews_cells.go`

## The views' groups belong to a name and a root

The GlobeMap's and the Mindmap's groups are kept in the workspace's graph file, under its root. A
workspace can be removed and its name added again at another root, whose graph file is another one.
So the store, both views and their settings know whose groups they hold by the workspace's name and
its root, never by its name alone.

- **Another root's groups are never drawn or listed.** They are read again from the new root's file
  when the view or its settings open.
- **An edit of them is not saved.** Saved, the whole list would take the place of the new root's
  groups. The settings read and show the new root's in their place, and the next edit is theirs.
- **What is made of a file goes back into that file.** First groups, and those that Add missing adds,
  are written into the graph file that was read for them, whatever root the name has by then.
- **A graph file that can't be read is never written.** Somebody edited it by hand and left a mistake in
  it, say. The views show the groups they would make for a workspace without a file; the settings take
  no edit and say why. The file is read again at the next map in a terminal or a window's GlobeMap, and
  whenever the settings open.

In the code: `tui/relations/graphstore.go` (`wsRoot`), `tui/relations/groupeditor.go` (`moved`)

## Process stats

AutoDoc reports what its own processes use. One package reads a process: resident and peak memory,
CPU seconds so far, Go memory, goroutines and start time. Each OS's reading is its own file:
getrusage on Linux and macOS, GetProcessTimes and the working set on Windows. A size a platform
cannot report is 0. The daemon serves its own as `sys.stats`, and the app answers
`autodoc.app.stats()` from the same package. CPU stays cumulative seconds; a reader takes a
percentage between two samples.

In the code: `core/procstat/procstat.go`, `rpc/sys.go`

## Lua cards

`autodoc.ui.card{title, text, every, tick}` shows a script's Markdown in one docked card panel and
returns a handle: `card:set(text)` replaces it, `card:close()` ends it. The card is drawn Rendered,
so a `vega-lite` fence draws as a chart: in the GUI natively, in a terminal on the card's page, in
cells, as a note's Rendered view draws one. `autodoc.ui.charts()` says whether a card draws charts. `tick` runs every `every` ms (never faster than 250 ms) while the
panel is open, and a close and reopen never leave two tick chains. One panel shows one card: a new
card replaces the old, whose handle then does nothing, and `:lua-reload` ends it.

In the code: `tui/luacard.go`, `tui/cardpage.go`, `tui/luahost.go`

## The usage card

`:usage` is the first card, shipped as a Lua file: the daemon's and the app's memory and CPU, and
the workspace's index, refreshed each second while the card is open. Line charts of the last minute
follow the tables, in a window and in a terminal alike.

In the code: `tui/lua/usage.lua`, `tui/luacard.go`

## Six languages

AutoDoc's UI, in the terminal and the GUI, speaks English, Korean, Japanese, Simplified Chinese,
Spanish and Brazilian Portuguese, on the UI library's localization with no new mechanism. One
catalog set serves both builds. The language is one store-wide preference, `tui.language`, chosen
in Options › Language and in Preferences; a switch relabels everything in one frame, and text
AutoDoc composes in Go is composed again. A stored language this build does not offer shows as
English and the store keeps it.

- Help › Tutorial reads `docs/tutorials/<tag>/` in the UI's language, falling back to the English
  page of the same name. The Reference Book stays English.
- Tests gate it: every id used is in the English catalog, every shipped language covers every id,
  the library's checks find no wrong mnemonic or collision, and a switch relabels an open dialog.

In the code: `tui/language.go`, `tui/feature/feature.go`, `tui/tutorial.go`, `tui/qml/i18n/`

## The documentation site

`docs/` is published as a website by AutoDoc's own HTML export, not a second renderer.
`autodoc --export=site --output _site docs` builds the sections `docs/site.toml` names, each
folder's Markdown a page in file-name order with its `README.md` as the index. Every page gets
relative links to the other pages (so the site works under any path), a sidebar, and previous and
next links. The export package only reads; the command writes the pages, into a new or empty folder
that is never inside `docs`. A pushed `v*` tag builds and deploys the site to GitHub Pages, so the
site matches the release.

In the code: `core/export/site.go`, `app/export.go`, `docs/site.toml`, `.github/workflows/pages.yml`

## Charts drawn as SVG

The site and `--export=html` draw Vega-Lite charts as the app does, in either build. Each build
passes the export a chart hook that lays the chart out with golib's chart code and writes it as
inline SVG in the export's palette. A chart outside the supported subset is captioned with the
reason. The export package never imports the GUI. The GUI build lays the chart out with the
window's chart code and measures its labels with the window's fonts. A build without the GUI (the
terminal's, a headless server's) uses golib's `chart/vegalite`, which needs no window system, and
measures its labels by Helvetica's advances, since it has no fonts loaded. The browser draws the
labels in its own sans-serif either way. Measured widths are an approximation in both builds, and
what is laid out from them (margins, tick spacing, a legend's place) can differ between the two;
neither build promises the browser's exact layout. The site workflow still builds with `-tags gui`, for the measured labels; it needs
the window system's libraries but no display.

In the code: `app/exportchart.go`, `app/exportchart_on.go`, `app/exportchart_off.go`, `app/export.go`, `.github/workflows/pages.yml`, `.github/workflows/ci.yml`

## The tui package's feature map

The `tui` package is splitting into one package per feature, under a small kit they share, with the host (the program, its buffers and its panels) left in `tui` and importing them all.
- **The kit:** `tui/feature` holds the feature interfaces, commands, panels, pickers and notices.
- **The features:** `tui/crew`, `tui/todos`, `tui/scripting`, `tui/plugins`, `tui/terminals`, `tui/relations`, `tui/page`, `tui/searchsetup`, `tui/system` and `tui/explorer`.

Imports point down only:

| Feature | May use |
|---|---|
| `crew`, `relations`, `searchsetup`, `explorer` | the kit |
| `todos`, `scripting`, `system` | the kit, `crew` |
| `plugins` | the kit, `crew`, `scripting` |
| `terminals` | the kit, `scripting` |
| `page` | the kit, `scripting`, `relations` |

Nothing imports the host. Until the files move, each file's group is set by its name, and a guard type-checks the package in both builds.
- It lists every name a group uses outside what it may use, in a ledger that may only shrink.
- A new crossing fails until the code uses an allowed group, or the name moves.
- A crossing that is gone fails until its row is removed.
- A step of the split may add rows, named in its pull request with the step that removes them. The per-test seams are one: until each feature has its own, the features read the host's.
- Empty is the destination. After the split, the same guard checks the imports instead.

The whole-program tests stay in `tui`: they drive the host and read its state, which an external test package can't see.

In the code: `internal/tuiaudit/tui_coupling_test.go`, `internal/tuiaudit/testdata/tui_coupling.txt`, `tui/feature/feature.go`

## Line endings

AutoDoc writes LF line breaks on every platform, Windows included: the editor holds a file's text with LF whatever the file has, as golib's text model reads CRLF and a lone CR as LF. The one exception is a file that already uses CRLF, where most of its line breaks are CRLF. It's written back with CRLF, so editing a Windows user's file changes the lines edited, not every line of it; Save As carries it to the new name too. A file with as many LF as CRLF breaks is LF's, the default. A batch file (`.bat`, `.cmd`), which `cmd.exe` reads reliably only with CRLF, keeps its CRLF this way too. A file changed on disk while open is reloaded as the editor holds it, LF, with its line breaks noted again, so only its changed lines are replaced and the cursor stays on an unchanged one.

In the code: `tui/lineendings.go`, `tui/files.go`, `tui/diskwatch.go`

## Splits

Decided 2027-01-02. A program that [runs AutoDoc's UI](contract.md#another-program-runs-the-ui) may have its page
split into several editors side by side (`tui.Product.Splits`). AutoDoc's own window has one editor.

- **At most** three columns, with two splits in each, and each split at least 40 cells by 8.
- **The page is the split with the keyboard.** The title's breadcrumb, the outline, the links, the preview pane,
  Find and the status line are the page's, and follow it. A file chosen opens there, also when another split
  shows it.
- **A file is open once**, however many splits show it: one text, one undo, one tab. The cursor, the scroll and
  Raw or Rendered are each split's. The registers are the window's.
- **Closing a split closes no file.** `:q` closes the split while there are several, and quits from the last, as
  Vim's does; `:qa` always quits. `:q!` throws nothing away with a split: the file stays open, its changes unsaved.
  Closing a file leaves the splits that showed it, each on the file that was
  used last before it.
- **With Vim's keys `Ctrl+W` is the splits'**, and opens their card, wherever a widget leaves it. With a text
  editor's keys it picks the workspace, as it does in AutoDoc, and the splits' card is `SPC c`.
- **Without room** no split opens, and it says so. A window that becomes too small shows the page's split alone,
  and the others when there is room again.
- **A session keeps them**: each split by its file, and the sizes. A program without splits opens the same
  session with the page's file.

Every editor is in the layout from the start, hidden until a split shows it. So a split that opens between two
others moves no widget, and no editor loses its place. What stands in one editor alone (a CSV file's table, the
frontmatter's check and its line, an HTML file's page) is the split's own.
