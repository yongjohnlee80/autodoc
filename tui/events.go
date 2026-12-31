package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"

	"github.com/yongjohnlee80/autodoc/rpc"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// PEER CHANGES — what other clients of the daemon changed
// (docs/decisions/search.md#workspace-providers-and-peer-changes).
//
// The daemon logs every configuration and lifecycle change with the token of the client that made
// it; this TUI follows the log (sys.events) once a second, as long as its connection lasts. A
// change another client made, or the daemon saw itself (a schema file edited), refreshes what it
// touches and says so once, in a notification: focus stays where it is, and the file in the editor
// is never replaced. This TUI's own changes are not announced back to it. A cursor the log no
// longer covers is answered with a snapshot (the workspaces listed again) and the log's head.

// eventsEvery is how often the log is asked; eventsPage how much of it at once.
const (
	eventsEvery = time.Second
	eventsPage  = 100
)

type peerEvent struct {
	seq                             int64
	kind, workspace, client, detail string
}

// followEvents starts following the log from where this connection's hello said it was.
func (h *Host) followEvents() {
	h.evCursor = h.session.EventsHead()
	h.wsTook, h.wsHeldList = nil, nil
	h.evMissed, h.evNone = true, false // what came before the hello is not heard of
	h.pollEvents(h.session.Gen())
}

// pollEvents asks for the events after the cursor, applies them, and asks again: at once while
// more wait, else a second later, while the connection gen lasts.
func (h *Host) pollEvents(gen uint64) {
	since, waited := h.evCursor, h.wsHeldList != nil
	type answer struct {
		events []peerEvent
		cursor int64
		more   bool
		err    error
	}
	do(h, func(ctx context.Context) answer {
		res, err := h.call(ctx, "sys.events", since, int64(eventsPage))
		var re *golibrpc.Error
		if errors.As(err, &re) && re.Code == rpc.CodeCursorExpired {
			// too far behind (or another store): the head, after a snapshot
			res, err = h.call(ctx, "sys.events", int64(-1), int64(1))
			if err != nil {
				return answer{err: err}
			}
			return answer{cursor: feature.Num(feature.AsMap(res), "cursor"), err: errEventsExpired}
		}
		if errors.As(err, &re) && re.Code == rpc.CodeUnsupported {
			return answer{err: errNoEventLog}
		}
		if err != nil {
			return answer{err: err}
		}
		m := feature.AsMap(res)
		a := answer{cursor: feature.Num(m, "cursor")}
		a.more, _ = m["more"].(bool)
		for _, e := range feature.AsList(m["events"]) {
			em := feature.AsMap(e)
			a.events = append(a.events, peerEvent{seq: feature.Num(em, "seq"), kind: feature.Str(em, "kind"), workspace: feature.Str(em, "workspace"),
				client: feature.Str(em, "client"), detail: feature.Str(em, "detail")})
		}
		return a
	}, func(a answer) {
		if h.session.Gen() != gen {
			return // the connection ended: the next one follows from its own hello
		}
		switch {
		case errors.Is(a.err, errEventsExpired):
			h.evCursor = a.cursor
			h.evMissed = true // a rename may be among them, never to be heard: the listing is all there is
			h.loadWorkspaces()
			if h.product != nil { // a grants.changed may be among the events missed
				h.loadGrants()
			}
		case errors.Is(a.err, errNoEventLog):
			if h.evNone = true; h.wsHeldList != nil {
				h.loadWorkspaces()
			}
			return // a server that keeps no event log: nothing to follow
		case a.err != nil:
			// a failed poll is retried; the cursor stays
		default:
			h.evCursor = a.cursor
			h.applyEvents(a.events)
			if waited && !a.more && h.wsHeldList != nil {
				// all that was logged before this poll is heard: what the listing says and it does not is
				// this window's own change, by a script say, which nothing else tells of
				if len(h.namesGone(h.wsHeldList)) > 0 {
					h.evMissed = true
					h.loadWorkspaces()
				}
				h.wsHeldList = nil
			}
		}
		if a.more && a.err == nil {
			h.pollEvents(gen)
			return
		}
		h.after(eventsEvery, func() {
			if h.session.Gen() == gen {
				h.pollEvents(gen)
			}
		})
	})
}

var (
	errEventsExpired = errors.New("tui: the event cursor expired")
	errNoEventLog    = errors.New("tui: the server keeps no event log")
)

// tookName counts this window's own renames to name that it knows of (n 1) and the log has told of (-1).
func (h *Host) tookName(name string, n int) {
	if h.wsTook == nil {
		h.wsTook = map[string]int{}
	}
	h.wsTook[name] += n
}

// workspaceChanges are a workspace's events that change only its settings, each one's notice by its
// catalog id: %1 the workspace, %2 who changed it.
var workspaceChanges = map[string]string{
	"workspace.added":            "autodoc.notice.events.workspace_was_added",
	"workspace.patterns":         "autodoc.notice.events.workspace_its_rules_were_changed_reconciling",
	"workspace.schema":           "autodoc.notice.events.workspace_its_frontmatter_schema_changed",
	"workspace.text_extensions":  "autodoc.notice.events.workspace_its_text_types_were_changed",
	"workspace.section_size":     "autodoc.notice.events.workspace_its_section_size_was_changed",
	"workspace.embedding_policy": "autodoc.notice.events.workspace_its_embedding_policy_was_changed",
	"workspace.provider":         "autodoc.notice.events.workspace_its_embedding_provider_was_changed",
	"workspace.databases":        "autodoc.notice.events.workspace_its_database_settings_was_changed",
}

// backendChanges are the backend's events, each one's notice by its catalog id: %1 who changed it.
var backendChanges = map[string]string{
	"embedding.cancelled": "autodoc.notice.events.the_model_switch_was_cancelled",
	"embedding.providers": "autodoc.notice.events.the_embedding_providers_were_changed",
	"ranker.switched":     "autodoc.notice.events.the_ranker_in_use_was_changed",
	"ranker.providers":    "autodoc.notice.events.the_rankers_were_changed",
}

// applyEvents refreshes what other clients' changes touched and tells of each, once.
func (h *Host) applyEvents(events []peerEvent) {
	self := h.session.Client()
	var notices []string
	relist, recheck, reranked, regrant := false, false, false, false
	for _, e := range events {
		if e.client == self && self != "" {
			if e.kind == "workspace.renamed" {
				h.tookName(e.detail, -1)
			}
			continue // this TUI's own change: it already knows
		}
		if h.reg.Event(e.kind, e.workspace, e.detail) {
			continue // a feature's own kind: the feature tells of it
		}
		if e.kind == "grants.changed" { // some program's: this window's own are read again
			regrant = regrant || h.product != nil && e.detail == h.product.Name
			continue
		}
		by := h.tr("autodoc.notice.events.by_another_client")
		if e.client == "" {
			by = h.tr("autodoc.notice.events.on_disk")
		}
		var notice string
		switch e.kind {
		case "workspace.renamed":
			if e.detail != "" {
				h.renameWorkspaceRow(e.workspace, e.detail) // listed under its new name before the relisting
			}
			if e.workspace == h.ws && e.detail != "" {
				h.ws = e.detail // the same root and index under its new name: nothing to reopen
				h.showWhere("")
				h.kbRenamed(e.workspace, e.detail)
			}
			h.workspaceRenamed(e.workspace, e.detail)
			notice = h.trf("autodoc.notice.events.workspace_was_renamed", e.workspace, e.detail, by)
			relist = true
		case "workspace.removed":
			// a removal logged before this window's own rename to that name, and heard of after it, is of
			// the one that had the name before: that rename settled its files
			if h.wsTook[e.workspace] <= 0 {
				h.settleGone([]string{e.workspace})
			}
			notice = h.trf("autodoc.notice.events.workspace_was_removed", e.workspace, by)
			relist = true
		// the daemon's own: what its start sweep removed (docs/decisions/store.md#the-start-sweep)
		case "models.reclaimed":
			notice = h.trf("autodoc.notice.events.workspace_reclaimed", e.workspace, e.detail)
		case "store.compacted", "store.compact_skipped":
			notice = e.detail
		case "embedding.switched":
			notice = h.trf("autodoc.notice.events.embedding_model_switched_to_files_are_re_indexin", e.detail, by)
		default:
			if id, ok := workspaceChanges[e.kind]; ok { // the list is read again
				notice, relist = h.trf(id, e.workspace, by), true
				recheck = recheck || (e.kind == "workspace.schema" && e.workspace == h.checkedIn())
			} else if id, ok := backendChanges[e.kind]; ok {
				notice = h.trf(id, by)
				reranked = reranked || strings.HasPrefix(e.kind, "ranker.")
			}
		}
		if notice != "" && !slices.Contains(notices, notice) {
			notices = append(notices, notice)
		}
	}
	for _, n := range notices {
		h.notify(n)
	}
	if reranked {
		h.ai.Reranked()
	}
	if reranked {
		h.loadStageRanker(true)
	}
	if regrant {
		h.loadGrants()
	}
	if relist {
		h.loadWorkspaces()
	}
	if recheck {
		h.validateSoon(validateDelay)
	}
}

// keepDraftOnLeave is keepDraftsOf the workspace in use, about to go.
func (h *Host) keepDraftOnLeave() { h.keepDraftsOf(h.ws) }

// keepDraftsOf settles the buffers of the workspace ws, which is gone or about to go: a buffer
// with unsaved text becomes an untitled draft (its path names a workspace that no longer exists),
// and the others close. A buffer that becomes a draft is another page: another file's (file.gen),
// so an answer still coming for the file it was is dropped. Outside files are in no workspace: they
// stay as they are.
func (h *Host) keepDraftsOf(ws string) {
	kept := false
	for _, b := range slices.Clone(h.buffers) {
		if !b.file.open || b.file.outside() || b.file.ws != ws {
			continue
		}
		if !b.file.dirty {
			h.dropBuffer(b)
			continue
		}
		h.unwatchFile(b) // a draft now: no file to follow
		b.file.open, b.file.path, b.file.version = false, "", ""
		b.file.dropBase()
		b.file.disk, b.file.diskVersion, b.file.diskAsked = diskSame, "", ""
		b.file.gen++
		b.buf.SetName("")
		kept = true
		if b == h.active {
			h.showPage()
			h.setDirty(true)
		}
	}
	h.syncBuffers()
	if kept {
		h.notify(h.tr("autodoc.notice.events.the_unsaved_text_is_kept_as_an_untitled_draft_ct"))
	}
}
