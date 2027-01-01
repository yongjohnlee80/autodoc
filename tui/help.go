package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// HELP — the keys, the commands, and what each needs (a key that silently needs something reads as
// broken).

// helpText is Help › Keys: the Window's keys, each card as it lists its keys (feature/keys.go), every
// command of the catalog (feature/catalog.go) with its ':' names and its keys, more naming keys the key
// catalog does not hold (a plugin's SPC p letter), then the page, the panels and what a key needs.
func helpText(k feature.Keyset, cat *feature.Catalog, more map[string][]string) string {
	cmds := helpCommands(k, cat, more)
	if cmds != "" {
		cmds += "\n\n"
	}
	moved := k.HelpMoved()
	if moved != "" {
		moved += "\n\n"
	}
	return k.TextID("autodoc.help.keys", helpKeys) + "\n\n" + moved + k.HelpCards() + "\n\n" + cmds + k.TextID("autodoc.help.rest", helpRest) +
		"\n\n" + k.TextID("autodoc.help.layout", helpLayout)
}

// commandsChanged is the catalog changed: F1 is made anew once the loop is free, however many
// commands a script registers at once.
func (h *Host) commandsChanged() {
	if h.p == nil || h.helpPosted {
		return
	}
	h.helpPosted = true
	h.p.Post(func() {
		h.helpPosted = false
		h.helpNow = helpText(h.keys, h.cat, h.plugins.pluginLetters)
		h.set("App.helpText", h.helpNow)
	})
}

// helpCommandsHead heads F1's COMMANDS.
const helpCommandsHead = "COMMANDS (each by its id, which Lua's autodoc.run(id) runs; its : names; its keys; what it does)"

// helpGroups are the catalog's sources as F1 heads them, in its order.
var helpGroups = []struct {
	source feature.Source
	head   string
}{{feature.SourceBuiltin, "AutoDoc's"}, {feature.SourceFeature, "the features'"}, {feature.SourceLua, "yours, in Lua (autodoc.command)"}, {feature.SourcePlugin, "the plugins' (SPC p)"}}

// helpCommands is F1's COMMANDS: every entry by its source, each line its id, its ':' names, its
// keys and its title. The names are the ones it owns now, so F1, ':' and its completion name the
// same owner. "" with no catalog.
func helpCommands(k feature.Keyset, cat *feature.Catalog, more map[string][]string) string {
	if cat == nil {
		return ""
	}
	width := 0
	for _, e := range cat.Entries() {
		width = max(width, utf8.RuneCountInString(e.ID))
	}
	var b strings.Builder
	b.WriteString(k.TextID("autodoc.help.commands", helpCommandsHead))
	for _, g := range helpGroups {
		var lines []string
		for _, e := range cat.Entries() {
			if e.Source != g.source {
				continue
			}
			names := cat.Owned(e.ID)
			for i, n := range names {
				names[i] = ":" + n
			}
			keys := append(keysOf(k, e), more[e.ID]...)
			lines = append(lines, fmt.Sprintf("    %s%s  %s · %s · %s", e.ID, strings.Repeat(" ", width-utf8.RuneCountInString(e.ID)),
				orDash(strings.Join(names, " ")), orDash(strings.Join(keys, ", ")), k.TextID("autodoc.cmd."+e.ID, e.Title)))
		}
		if len(lines) > 0 {
			b.WriteString("\n  " + k.Text("autodoc.help.group.", g.head) + "\n" + strings.Join(lines, "\n"))
		}
	}
	return b.String()
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// keysOf are the keys that run e, as help names them: its Cmd's, and its twin's.
func keysOf(k feature.Keyset, e *feature.Entry) []string {
	var out []string
	for _, key := range k.Keys {
		if key.Cmd == e.ID || e.Twin != "" && key.Run == e.Twin {
			if n := keyName(k, key, 0); !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// keyName is key as typed from the page: a Window key's own name, a leader key after SPC, a key
// on a card after the keys that open the card.
func keyName(k feature.Keyset, key feature.Key, depth int) string {
	show := k.Shown(key)
	if key.Card == feature.Leader {
		return "SPC " + show
	}
	if key.Card == "" || depth > len(k.Cards) {
		return show
	}
	i := slices.IndexFunc(k.Keys, func(o feature.Key) bool { return o.Opens == key.Card })
	if i < 0 {
		return show
	}
	return keyName(k, k.Keys[i], depth+1) + " " + show
}

const helpKeys = `KEYS
  Space       the leader card, in Normal mode: a key runs its command (its list is the card);
              Ctrl+Space opens it in every editor mode
  Ctrl+G, SPC /, SPC SPC  search the workspace, by words and meaning: the hits on the left,
              the file on the right at the hit; beneath, a checkbox per stage it can run
              (Lexical; Semantic with a model in use; Rerank, naming the ranker, with one in
              use): a change searches again, and one of Lexical and Semantic stays checked
  /           find a word in the pane with the keyboard (the page, the explorer, the links);
              n and N find it again, forward and back. In the page its words are marked, and
              "finding …" shows at the top right: its ✕ clears it, as Search › Clear find does.
              In the Text mode / types a slash: Search › Find in page, Find next, Find previous
  * #         in the page, in Vim's Normal mode, find the word under the cursor, whole, on or
              back (g* g# as part of a word too): it becomes the page's find, so n and N go on
  SPC o       open a document: a filter over the workspace's files, with a preview
  SPC b       the buffer card: 1 to 9 show the 1st to the 9th buffer in the tabs' order (H and
              L's), 0 the 10th; d closes the one shown (File › Close buffer, :bd), asking first
              over unsaved changes; r and l close the buffers to its right and left, nearest
              first, each asked about as d asks: a Stay stops there, that buffer shown; s
              switches buffer (Go › Buffers…, :b), the open files and drafts each previewed with
              its unsaved text; b goes back
  H L         in the page, in Vim's Normal mode, the buffer before or after the shown one, in the
              order of the GUI's tabs, wrapping (bufferline's Shift+h / Shift+l): this replaces
              Vim's H and L (the screen's top and bottom line) in Normal mode only; Visual mode
              keeps them, and Insert mode types them. A script's own H or L (autodoc.map) wins
  Ctrl+O Ctrl+I  back and forward along the jumps (Vim's jump list, in Normal mode): a link
              followed, a document opened from a picker, the explorer, the links or the
              recent files, and the page's own jumps (G, gg, %, { }, a mark's). Back to another
              document opens it where you left it, in the view you left it in
  SPC f       open a file anywhere on the disk (File › Open file…), with a preview: one in a
              workspace's folder opens there; any other is in no workspace, so it has no
              search, links, backlinks, frontmatter check or embeddings (the status line says so)
  SPC r       the recent files, the newest first, of every workspace (File › Recent files…);
              one of another workspace opens there
  SPC d       view the Mermaid diagram at the cursor (File › Preview Mermaid diagram…; the
              editor's right-click View diagram)
  SPC H       preview the note as HTML (File › Preview HTML)
  File › Open with Default App  the file in the desktop's default app: a PDF in its reader, for
              what its derived text cannot show
  Ctrl+N      new file, in any folder (File › New file…; SPC n); .md added when it has none
  Ctrl+S      save the file
  Ctrl+;      the command line, in every editor mode (:, in Vim's Normal mode): :w, :find,
              :table, your Lua commands … (Search › Command line…; a terminal needs kitty's
              keyboard protocol to send Ctrl+;)
  Ctrl+W      switch workspace (SPC w too); Manage… adds, renames and deletes them. In the Vim
              editor mode's Insert, Ctrl+W is Vim's: it deletes the word before the cursor (Esc
              first to switch). Insert's Ctrl+U deletes back to the indent, and Ctrl+O runs one
              Normal-mode command
  Ctrl+h/j/k/l  in Normal mode, to the open panel on that side, and back to the page; in the
              terminal and agent panels too, while typing (Options › Terminal turns that off),
              and arriving there by one of them you type at once
  F6 and Shift+F6  the next or the previous open widget: the editor and the panels, never the
              menu bar. SPC Tab, or :go <name>, goes to one by name (Go › Widget…)
  F10, Alt+letter  the menu bar, shown by default (Options › Editor preferences can hide it until then).
  SPC m       show and focus the menu bar; again hides it
              On a Mac, Option+letter is Alt+letter (US layout; Option+E, I, N, U are dead
              keys there), and F10 may need Fn
  SPC k       the editor mode: Vim (modal) or Text (modeless, an ordinary text editor's keys)
  ?           the Vim keys' card, at the bottom right (Normal mode); ? again closes it
  SPC h       the notifications' history (Go › Notifications…)
  F11, SPC z  maximize or restore the terminal or the agents (the one with the keyboard, in a
              shell too, else the newest open), as their tab menu's Maximize: a program in a panel
              never gets F11; a terminal emulator that takes F11 itself (GNOME Terminal's full
              screen) keeps it: SPC z always works
  Ctrl+Tab and Ctrl+Shift+Tab  the next or the previous tab of the terminal or the agents (the
              one with the keyboard), round; its program never gets them (Ctrl+\ first sends
              one). In a terminal, only where it tells Ctrl+Tab from Tab (kitty's keyboard protocol)
  F1          this help (Help › Keys); Help › Tutorial… the tutorial;  Ctrl+Q quit
  Shift+F10, the Menu key, SPC .  the page's right-click menu, at the cursor
  Ctrl+= Ctrl+- Ctrl+0  in the GUI's window, zoom in, out, and back to 100% (Options › Fonts and
              zoom… chooses the fonts too); a terminal's own settings choose its font. Zoom
              stops before the window would be smaller than 80 × 20: enlarge it to zoom on
  Options › Renderer  in the GUI, what draws the window: Auto, Vulkan where it can, or
              OpenGL; the window takes it as it opens, so a change applies at the next start`

// helpRest is the help after its keys and the leader card.
const helpRest = `THE PAGE
  The file is a page 120 columns wide, centred, the ruler at its edge (Preferences sets the
  width). In the Vim editor mode, i types and Esc goes back to Normal; in the Text mode, typing
  types. With no file open, the page is an untitled
  draft: type, and Ctrl+S names and saves it. The status line (SPC t) shows the mode, the file,
  and [+] while it has unsaved changes, and on its right what the page says (a find's result).
  The page's frame shows where the cursor is: the headings above it in Markdown, the key path in
  YAML. SPC O (Go › Outline…) lists the file's headings, unsaved ones too; Enter jumps there.
  Long lines wrap at the page's width, and line numbers can show: View › Wrap long lines, Line
  numbers, or Preferences.
  A PDF or DOCX opens as its derived text, read-only, where the daemon's build derives it: the
  frame and the status line say [PDF · read-only]. Motions, find, copy and the outline work;
  edits and saves do not. File › Open with Default App opens the original. A long one shows as much as one read
  carries, and says where it was cut.
  An HTML file asks first: Simplified, its derived text read-only as above, or Raw, the HTML
  itself to edit and save. A raw file's Rendered view (Ctrl+T) is its page, in the GUI and in
  the terminal: j k or
  the arrows scroll, Ctrl+D Ctrl+U half a page, g G the ends, and its links open as notes,
  files or the browser. Its stylesheets and images load from its workspace (a file outside every
  workspace: its own folder only; add the folder as a workspace for a site sharing ../assets).

NOTIFICATIONS
  What happens (a save, the connection, indexing) is a notification in a corner, saying how long
  ago it came; up to three show, the rest wait. A finished one stays a few seconds; a task's
  progress stays until it ends. Preferences sets the corner and the seconds; SPC h lists them.

THE PANELS
  The explorer is one panel of two tabs: Explorer (SPC e), every workspace's folders and files,
  and Links (SPC l), what this file is connected to, by kind: superseded by, supersedes, sources,
  cited by, amends, amended by, related, adr, its links and its backlinks, then what names nothing
  and the supersession loops. d in the links shows the files two links away, under the one that
  reaches them. It opens over the page from its side (Preferences sets which): SPC e and SPC l
  open it on their tab, or go to it from the other, and on their own tab close it, as Escape
  does; Ctrl+PageUp and Ctrl+PageDown change tabs. At the strip's right end, _ hides it to the
  dock, whose icon shows it again as it was, + maximizes it (again to restore), and x closes it.
  Enter on a file opens it, closing the panel from the Explorer and hiding it from the Links.
  SPC j goes to the link under the cursor: the document it names, else its web address or file.
  SPC b b goes back to the previous document, where you left it (Ctrl+O steps back one jump at
  a time, within a document too). The page's right-click menu has both, Go to link (on a link)
  and Back.
  In the GUI the pointer tells what a click does: an I-beam over text, a hand where a click
  follows a link (the HTML pane's links and the links' rows), arrows on an edge or divider to
  drag. A link in the editor is followed with SPC j or the menu, not a click, so it keeps the
  I-beam.
  The agent (SPC g, Go › Agent) runs an AI agent's CLI over the page, from the top unless
  Preferences sets another edge or the centre: the default of System › Agent profiles… (SPC G),
  each profile a name and the command that starts it (claude, codex…).
  It starts in AutoDoc's own folder for the workspace, told about the workspace in AGENTS.md and
  CLAUDE.md there, and keeps running while hidden. Each agent has a tab, named by its codename:
  + on the strip offers the profiles (a running one goes to its tab, a stopped one starts), and
  a tab's menu (≡, a right click anywhere on the strip or on an empty panel, or Enter on the
  strip) has Go to ›, Restart, Close (asked first while the agent runs), Profiles…, Resume, Theme and
  font…, Maximize (Restore while it fills the dock area) and Hide, which closes the panel and
  leaves every agent running; Use in the profiles
  starts another too.
  The strip's _, + and x, at its right end, hide the panel, maximize it (again to restore), or stop
  every agent and close it, asked once while any runs.
  SPC a b (:agent-buffer) hands the page to an agent, and SPC a f (:agent-forward) the selection,
  else the clipboard: to the agent running, or one chosen; SPC a is the agents' card, g and G on
  it the panel and the profiles. Each asks what the agent should do with it, and sends that as a
  request from you: a saved page as its workspace, path and version, never its text; a page with
  unsaved changes, the draft, a selection or the clipboard as text, 8 KiB at most.
  The terminal (SPC ` + "`" + `, Go › Terminal) runs your shells in the workspace's folder, at the bottom
  or wherever Preferences puts it (top, left, right, or centred), each place with its own size.
  A shell starts when it opens with none, and keeps running while hidden. Each shell has a tab:
  + adds one, and a tab's menu has Go to ›, New, Close, Resume, Theme and font…, Maximize (Restore)
  and Hide (the panel closed, every shell running on). The strip's _ does the same, + maximizes it
  (again to restore), and x stops
  every shell and closes the panel, asked once while any runs. Theme and font… (Preferences' terminal row and Options › Fonts
  and zoom… too) sets the terminals' theme, their text, background and cursor only, a program's
  own colours staying its own, and in a window their font; Esc in it puts back what was there. Every key goes to the
  shell, Esc too, but Ctrl+Z (no program stops on it, and Resume wakes one a suspend stopped)
  and Ctrl+h/j/k/l, which move between panels. Ctrl+\ then one of these sends it to the program
  after all: Ctrl+\ Ctrl+j is an agent's newline, Ctrl+\ Ctrl+l clears the shell. In a terminal
  whose Backspace sends ^H (stty erase ^H), Ctrl+H can't be told from Backspace without kitty's
  keyboard protocol: there Ctrl+H is Backspace everywhere, the page's Normal mode included. In one
  whose Backspace is DEL but whose Ctrl+Backspace sends ^H (GNOME Terminal, Windows Terminal),
  that Ctrl+Backspace is Ctrl+H and moves a panel. kitty, Ghostty, WezTerm and foot tell them apart.
  Ctrl+T (or Ctrl+\ Ctrl+n) leaves for Normal mode, where h j k l, w b e, gg G,
  Ctrl+u/d/b/f, / and ? move over its history, v or V selects and y copies, and Ctrl+T, i or
  Enter goes back. The agent panel's keys are the same.
  Escape in Normal mode, or SPC ` + "`" + ` again, hides it; the keyboard goes to the topmost window still open. When
  a shell exits (exit, Ctrl+D) its tab closes, a failing exit kept as a notice; the last one's
  exit closes the pane, and the next SPC ` + "`" + ` starts another.
  Every panel moves and resizes. A drag of its title row moves it, and of its side or bottom
  border resizes it; Alt (Option on a Mac) with the left button drags it from anywhere in it,
  with the right button resizes it; SPC L (Go › Arrange panel…) does both by keys: h j k l or the
  arrows move it, H J K L or Shift with them resize it, Enter keeps it, Esc puts it back. It
  opens where it was left from then on. Go › Reset panel layout docks every panel at its edge
  again, as a new edge in Preferences does for one. A terminal may keep Alt+click for itself;
  the frame's drags and the keys always work.

WHAT A KEY NEEDS
  Everything here needs the daemon (autodoc --serve). --ui starts it when nothing answers; if it
  does not come up, Help › About names its log.
  Ctrl+S writes only over the version you opened. If the file changed on disk since, it asks:
  keep editing, reload the disk's version (u brings your text back), or overwrite it with yours.
  Open files follow the disk: a file changed elsewhere reloads in place when it has no unsaved
  changes (one undo step), and is marked "changed on disk" ([!]) and asked about when you next
  open or save it when it has; a file deleted on disk keeps its text, and a save creates it again.
  Preferences › files changed on disk can ask first for clean files too.
  A path must be one the workspace indexes (new workspaces include Markdown, text and YAML); others
  are refused.
  Semantic search needs an embedding provider, chosen in System › Search models (SPC s): a local Ollama with
  an embedding model, Ollama Cloud, or an OpenAI-compatible endpoint. Without one, search is by
  words, and the hits say "semantic off". The status line's mark names the model searching, and
  a change of model clears the search, its words and hits, to start afresh.
  File › Preview Mermaid diagram shows an image in the terminal only with all of: View › Image
  previews on; a terminal that confirmed kitty graphics (inside tmux, set -g allow-passthrough
  on); and a headless Chromium or Chrome. The image scrolls (arrows, j k h l, PgUp/PgDn, [ ],
  Home/End, the wheel) and Zoom in / Zoom out redraw it. Otherwise the diagram shows its source,
  and the preview says which was missing. View › Image previews off compares the two.
  File › Preview HTML opens a pane beside the editor: the note's page, live as you type,
  following the cursor, its links opening notes, files and the browser. Under --gui it is drawn
  natively and its text is selectable; in a terminal it is drawn in cells, its diagrams and
  charts too, with nothing needed on the host (it works over ssh).
  Under --gui, File › Preview option chooses what draws Mermaid diagrams, in Preview Mermaid
  diagram and the pane: Mermaid.js (the default; a headless browser, a few seconds a diagram, with
  zoom) or the Native Mermaid engine (golib's, at once, no zoom; a type it does not draw is still
  mermaid.js's).
  field:value in a search (type:adr) filters by a frontmatter field, and the line over the page
  names a file's frontmatter problems, only once the workspace has a schema: Manage… › Edit…
  names the file (suggested: .autodoc/schema.yaml). Without one, field:value is searched as words.
  Adding a workspace needs a directory: Markdown, text and YAML are indexed, .git skipped. A name or root
  another workspace has is refused. Deleting one removes its index only; its files stay.
  A workspace marked error has a root that is gone: bring the directory back and restart the
  daemon, or delete the workspace.
  autodoc --ui <name> opens that workspace; without a name, the one used last.
  Opening, switching or quitting over unsaved changes asks first: Save, Discard or Stay.`

// vimKeysText is the Vim editor mode's card (? in Normal mode, vimkeys.go): golib's Vim
// keyset as autodoc's page takes it.
const vimKeysText = `MOVE                          EDIT
h j k l  ← ↓ ↑ →  gj gk rows  i a    insert before, after the cursor
w b e ge words on, back, end  I A    insert at the line's start, end
W B E gE the same, by blanks  o O    open a line below, above
0 ^ $    start, text, end     x      delete the character
Enter -  next, previous line  D C    delete, change to the line's end
f t F T  to or till a char    dd yy  delete, copy the line
; ,      that again, back     cc S   change the line
%        matching bracket     d c y  + a move or object: dw c$ yiw
{ } ( )  paragraph, sentence  r J ~  replace a char, join, case
gg G 50% first, last, 50%     > <    indent, outdent;  .  repeat
H M L    top, middle, bottom  p P    paste after, before
Ctrl+d Ctrl+u  half a page    u      undo;  Ctrl+r  redo
Ctrl+b Ctrl+f  page up, down  Esc    back to Normal
Ctrl+o Ctrl+i  jump back, on  SELECT
  (across documents too)      v V Ctrl+v  characters, lines, block
                              y d x c  copy, delete, change them
INSERT                        r ~ u U > <  on the selection
Ctrl+w  delete a word back    I A    a block: type before, after
Ctrl+u  delete to the indent  o O    other end; a block's side
Ctrl+o  one Normal command    is as  a sentence, with d c y
R       Replace: typing              or in Visual
        overwrites, Backspace
        restores
  (Ctrl+W switches workspace in Normal mode; in Insert it is Vim's)
  (( ) and { } take a line of only blanks as empty, unlike Vim)
MARKS, REGISTERS, MACROS      FIND
ma  'a  ` + "`" + `a   set; to its line, place   /      a word in the pane
''  ` + "`" + `` + "`" + `      back to the last jump     n N    again, forward, back
                                      * #    the word under the cursor;
                                      g* g#  as part of a word too
"a  before y d c p: register a        AUTODOC
"+p the clipboard: in the GUI, what   SPC    the leader card: every command
    any app copied; in a terminal,    SPC SPC, SPC /, Ctrl+G  search
    what this editor last copied      ?      this card
qa … q  record a macro;  @a @@  play

COMMANDS (:, Tab completes)
:12  go to line 12      :w :q :wq :x :q!  save, quit
:find :replace :nohl    :table 3 4  :mermaid flowchart
:terminal  the terminal  :b 3 :b name  show a buffer  :bd  close it
your own: ~/.config/autodoc/lua/*.lua (autodoc.command)`

// author is AutoDoc's author, as NOTICE says.
const author = "Yong Sung John Lee"

// licence is how About names the licence.
const licence = "Licensed under Apache 2.0"

// AboutInfo is what Help › About lists, each on its own labelled line:
//
//	AutoDoc v0.1.37 (2026-10-11)
//
//	CONFIG: ~/.config/autodoc/config.toml
//	(log: ~/.local/state/autodoc/serve.log)
//	PLUGINS: ~/.config/autodoc/plugins
//	DAEMON SOCKET: /run/user/1000/autodoc.sock
//
//	AUTHOR: Yong Sung John Lee
//	Licensed under Apache 2.0
type AboutInfo struct {
	Version   string // the program's
	BuildDate string // the day it was built, YYYY-MM-DD; "" for none
	Config    string // the config file, or another program's config folder
	Log       string // the daemon's log, when --ui started it; "" is not shown
	Plugins   string // the plugins folder
}

// aboutHeadline is "AutoDoc <version> (<date>)", with another program's title for one, the date left out when there is none.
func (h *Host) aboutHeadline() string {
	s := h.product.title() + " " + h.aboutInfo.Version
	if h.aboutInfo.BuildDate != "" {
		s += " (" + h.aboutInfo.BuildDate + ")"
	}
	return s
}

// aboutText is About as plain text: the program's replacement (Options.About), or AutoDoc's lines,
// labelled as About.qml labels them (each label ends in its space).
func (h *Host) aboutText() string {
	if h.about != "" {
		return h.about
	}
	a := h.aboutInfo
	log := h.aboutLog()
	if log != "" {
		log += "\n"
	}
	return h.aboutHeadline() + "\n\n" +
		h.tr("autodoc.view.about.config") + a.Config + "\n" + log +
		h.tr("autodoc.view.about.plugins") + a.Plugins + "\n" +
		h.tr("autodoc.view.about.daemon_socket") + h.session.Address() + "\n\n" +
		h.tr("autodoc.view.about.author") + author + "\n" + licence
}

// aboutLog is About's line on the daemon's log; "" where there is none to name, as in another program.
func (h *Host) aboutLog() string {
	if h.aboutInfo.Log == "" {
		return ""
	}
	return h.trf("autodoc.text.help.log", h.aboutInfo.Log)
}

// aboutTextNow is About's plain text, with the last connect's failure when there is one, and then what
// aboutCutOffs says.
func (h *Host) aboutTextNow() string {
	text := h.aboutText()
	if h.connectErr != nil {
		text = h.trf("autodoc.text.session.the_last_connect_failed", text, h.connectErr.Error())
	}
	if cut := h.aboutCutOffs(); cut != "" {
		text += "\n\n" + cut
	}
	return text
}

// aboutErrorNow is About.qml's last lines: the last connect's failure, and what aboutCutOffs says.
func (h *Host) aboutErrorNow() string {
	var lines []string
	if h.connectErr != nil {
		lines = append(lines, h.trf("autodoc.text.session.the_last_connect_failed_2", h.connectErr.Error()))
	}
	if cut := h.aboutCutOffs(); cut != "" {
		lines = append(lines, cut)
	}
	return strings.Join(lines, "\n")
}

// aboutCutOffs says how often another program's window ran the installed autodoc once more, since it had
// ended without a word; "" when it never did.
func (h *Host) aboutCutOffs() string {
	if h.product == nil {
		return ""
	}
	n, last := h.product.cutOffs.so()
	if n == 0 {
		return ""
	}
	return h.trf("autodoc.text.product.autodoc_ended_without_a_word", n, last.Format(time.TimeOnly))
}

// aboutAfterConnect is About's text after a connect, which may have failed or found the daemon at a second run.
func (h *Host) aboutAfterConnect() {
	h.set("App.aboutText", h.aboutTextNow())
	h.set("App.aboutError", h.aboutErrorNow())
}

// aboutState is About's sources, line by line, for About.qml's labels: the plain text too, which a
// program's replacement uses, and the last connect's failure.
func (h *Host) aboutState() map[string]any {
	a := h.aboutInfo
	return map[string]any{
		"App.aboutText":      h.aboutTextNow(),
		"App.aboutCustom":    h.about != "",
		"App.aboutHeadline":  h.aboutHeadline(),
		"App.aboutConfig":    a.Config,
		"App.aboutLog":       h.aboutLog(),
		"App.aboutPlugins":   a.Plugins,
		"App.aboutSocket":    h.session.Address(),
		"App.aboutAuthor":    author,
		"App.aboutLicence":   licence,
		"App.aboutError":     h.aboutErrorNow(),
		"App.aboutCanUpdate": h.canUpdate(),
	}
}

// helpLayout is the help's last section: the base's windows, tiled or floating (tilelayout.go).
const helpLayout = `THE LAYOUT
  The page is a window of its own, and each panel (the explorer, the terminal, the agent, the
  results and the todos) floats over it or is tiled beside it, as its Layout says. Layout ›
  Tiled or Float is on every window's menu, right above Go to ›: the page's buffer strip, the
  terminal's and the agent's tabs, the explorer's and the todos' ≡, and the end of the results
  table's right-click menu. :layout [window] opens it over the page, the page's alone (Tab lists
  the windows). The page is tiled unless you float it; every panel floats unless you tile it.
  A tiled panel sits at the edge its Layout › Tiled › names (Left, Right, Top or Bottom), a
  share of the base across it (the preferences tui.<window>.tileEdge and
  tui.<window>.tileSize); Alt and a right drag move the border it
  shares, and its new share is kept. When the window is too small for the page and the panels
  tiled, the panel tiled last floats until the room comes back, then tiles again by itself: its
  Layout stays Tiled. A floating page moves and resizes up to the page's width, never closes,
  and comes forward when it takes the keyboard; when it is minimized, the dock's editor icon
  shows it again.
  Ctrl+h/j/k/l go to the window placed that way, tiled, docked or floating alike. Arrange panel
  (SPC L) moves a floating or docked panel; a tiled one is placed by its tile.`
