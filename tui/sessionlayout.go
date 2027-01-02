package tui

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/yongjohnlee80/autodoc/core/store"
	"github.com/yongjohnlee80/autodoc/core/worksession"
	"github.com/yongjohnlee80/autodoc/tui/agents"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	widgetcore "github.com/yongjohnlee80/golib/tui/widget/core"
)

// A SESSION'S LAYOUT — the files that are open in it, the one shown, whether the terminal panel is, and the
// agents that run, kept with
// the session (docs/decisions/sessions.md). A window that comes to a session finds its files open; a new
// session made from one that is over finds them too, and starts its agents anew when the user asked for
// that. Names only are kept: never a text, and never what an agent printed.

// layoutEvery is how often what is open is compared with what was kept.
const layoutEvery = 5 * time.Second

// layoutFiles is how many files a layout holds, the first ones.
const layoutFiles = 100

type sessionLayout struct {
	Files  []layoutFile `json:"files,omitempty"`
	Shown  int          `json:"shown"` // which of them, -1 for none
	Agents []string     `json:"agents,omitempty"`
	// Terminal is that the terminal panel is open, on a shell of the session's: a window that comes back
	// opens it. A new session has no shell to show in it.
	Terminal bool `json:"terminal,omitempty"`
	// Splits is the page's arrangement, each split by the file it shows (splits.go); empty for one split, and
	// unread by a program without
	Splits []layoutColumn `json:"splits,omitempty"`
}

type layoutFile struct {
	WS   string `json:"ws,omitempty"`  // "" is a file outside every workspace, by its absolute path
	UID  string `json:"uid,omitempty"` // the workspace's, whatever its name is by then
	Path string `json:"path"`
	Raw  bool   `json:"raw,omitempty"`
}

// sessionFrom is the session whose layout a window opens with.
type sessionFrom struct {
	id     string
	agents bool // its agents are started too
	// instead is that the window was to go back to it, and it is over
	instead bool
}

// layout is what is open now.
func (h *Host) layout() sessionLayout {
	l := sessionLayout{Shown: -1, Agents: h.agents.RunningCodenames(), Terminal: h.panelOpen["terminal"] && h.terminals.sessionShells() > 0}
	at := map[*openBuffer]int{}
	for _, b := range h.buffers {
		f := layoutFile{WS: b.file.ws, UID: h.uidOf(b.file.ws), Path: b.file.path, Raw: b.file.raw}
		if b.file.open {
			delete(h.layoutComing, b)
		} else { // one that the layout opened and that is still read; one that can't be read loses its tab
			f = h.layoutComing[b]
		}
		if f.Path == "" || len(l.Files) == layoutFiles {
			continue
		}
		if b == h.active {
			l.Shown = len(l.Files)
		}
		at[b] = len(l.Files)
		l.Files = append(l.Files, f)
	}
	l.Splits = h.layoutSplits(at)
	return l
}

// layOut opens what the session had open, once this window has the session, is in a workspace (another
// program's window also with none to enter) and knows the agents' profiles; from then on what is open is kept.
func (h *Host) layOut() {
	if h.layoutAsked || h.work == nil || !h.entered && !h.noWorkspace || !h.luaPrefsRead {
		return
	}
	if w, _ := h.work.now(); w == nil {
		return
	}
	h.layoutAsked = true
	if h.work.from.instead {
		h.work.from.instead = false
		h.notify(h.tr("autodoc.crew.session_instead"))
	}
	if h.workspaceGone != "" {
		h.notify(h.trf("autodoc.crew.session_no_workspace", h.workspaceGone, h.ws))
		h.workspaceGone = ""
	}
	from := h.work.from
	if from.id == "" {
		from.id = h.work.ID()
	}
	do(h, func(ctx context.Context) feature.AnswerOf[string] {
		v, err := h.session.Call(ctx, "session.history", from.id)
		var a struct{ Session store.WorkSession }
		if err == nil {
			err = readAnswer(v, &a)
		}
		return feature.Answered(a.Session.Layout, err)
	}, func(a feature.AnswerOf[string]) {
		if err := a.Err(); err != nil && feature.Code(err) != worksession.CodeNoSession && feature.Code(err) != golibrpc.CodeMethodNotFound {
			// what it had open isn't known: nothing is kept over it before it is
			core{h}.After(h.layoutEvery, func() { h.layoutAsked = false; h.layOut() })
			return
		}
		h.layoutKnown = true
		var l sessionLayout
		if a.Err() == nil && a.Value != "" && json.Unmarshal([]byte(a.Value), &l) == nil { // a new session has none
			h.openLayout(l, from.agents)
		}
		if from.id != h.work.ID() {
			a.Value = "" // it is another's: this session has none yet
		} else if _, n := h.work.waitingShells(); l.Terminal && n > 0 {
			h.showTerminals()
		}
		h.rejoinAgents() // the shells that are not shown are told of
		h.keepLayout(h.work.ID(), a.Value)
	})
}

// showTerminals opens the terminal panel with the session's shells in it, as it was. The keyboard stays where
// it is: nobody asked for the panel just now, and what is being typed would go to a shell.
func (h *Host) showTerminals() {
	h.showPanel("terminal")
	h.terminals.rejoin(false)
	h.terminalInFront(100)
}

// terminalInFront has the terminal panel over the page. As a window starts, a view may have been given the
// keyboard before it was laid out: it gets it with the next layout, and its window comes to the front then,
// over a panel opened meanwhile. That is looked for tries times, a second in all, and the panel left as it is
// when the keyboard still waits then: for a view that isn't laid out at all.
func (h *Host) terminalInFront(tries int) {
	c, _ := h.p.Find(h.split.id)
	if o, ok := c.(widgetcore.ContextOwner); ok && o.Context() != nil && o.Context().FocusPending() {
		if tries > 0 {
			core{h}.After(10*time.Millisecond, func() { h.terminalInFront(tries - 1) })
		}
	} else if h.panelOpen["terminal"] {
		h.raisePanel("terminal")
	}
}

// openLayout opens l's files beside what is open already, and starts its agents.
func (h *Host) openLayout(l sessionLayout, starts bool) {
	var shown *openBuffer
	files := make([]*openBuffer, len(l.Files))
	h.layoutComing = map[*openBuffer]layoutFile{}
	for i, f := range l.Files {
		ref := feature.FileRef{WS: h.wsNow(f.WS), Path: f.Path}
		if f.UID != "" {
			now, ok := nameOf(h.workspaces.All(), f.UID)
			if !ok {
				continue // its workspace is gone
			}
			ref.WS = now
		}
		b := h.bufferOf(ref)
		if b == nil {
			if b = h.active; b == nil || h.layoutComing[b].Path != "" || b.file.open || b.file.dirty || h.core.Value() != "" {
				b = h.newBuffer()
			}
			h.layoutComing[b] = layoutFile{WS: ref.WS, UID: f.UID, Path: ref.Path, Raw: f.Raw}
			b.file.raw = f.Raw
			h.activate(b)
			h.loadInto(b, ref.WS, ref.Path, nil, f.Raw, nil)
		}
		files[i] = b
		if i == l.Shown {
			shown = b
		}
	}
	if len(l.Splits) > 0 {
		h.openSplits(l.Splits, files, shown)
	}
	if shown != nil {
		h.activate(shown)
	}
	if !starts {
		return
	}
	profiles := h.agents.Profiles()
	for _, codename := range l.Agents {
		i := slices.IndexFunc(profiles, func(p agents.AgentProfile) bool { return p.Codename == codename })
		if i < 0 {
			h.notify(h.trf("autodoc.crew.session_no_profile", codename))
			continue
		}
		if _, err := h.agents.StartInstance(profiles[i]); err != nil {
			h.keep(err)
		}
	}
}

// keepLayout has the daemon keep what is open whenever it changed; kept is what session id has. One that
// takes its place, when its process is gone, has none.
func (h *Host) keepLayout(id, kept string) {
	core{h}.After(h.layoutEvery, func() {
		if h.work.goesOn() || h.work.ends() {
			return
		}
		if now := h.work.ID(); now != id {
			id, kept = now, ""
		}
		l := h.layout()
		b, err := json.Marshal(l)
		now := string(b)
		if h.sessionShelled != id && h.terminals.sessionShells() > 0 { // the daemon knows it by now, and its name may have got a number
			h.sessionShelled = id
			h.learnSessionName(h.sessionName)
		}
		if err != nil || now == kept || kept == "" && len(l.Files)+len(l.Agents) == 0 && !l.Terminal { // an empty session leaves no trace
			h.keepLayout(id, kept)
			return
		}
		h.useSession()
		do(h, func(ctx context.Context) feature.AnswerOf[string] {
			_, err := h.session.Call(ctx, "session.layout", id, now)
			return feature.Answered(now, err)
		}, func(a feature.AnswerOf[string]) {
			if a.Err() == nil { // else it is tried again: the daemon may not know the session yet
				if kept == "" { // it is known now: its name may have got a number
					h.learnSessionName(h.sessionName)
				}
				kept = now
			}
			h.keepLayout(id, kept)
		})
	})
}
