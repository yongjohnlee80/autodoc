package tui

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/yongjohnlee80/golib/parse/markdown"
	"github.com/yongjohnlee80/golib/paths"

	"github.com/yongjohnlee80/autodoc/core/kind"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// cursorLink is the link the cursor is on: its source text, as the daemon records a link's raw,
// and where it points (a Markdown link's destination, a wikilink's page).
type cursorLink struct {
	raw, dest string
	wiki      bool
}

// linkAt is the link under the cursor (a byte offset into source): a Markdown link, an autolink,
// or a wikilink naming a page. A wikilink to a heading of this note names none, so is none.
func linkAt(source []byte, cursor int) (cursorLink, bool) {
	doc := kind.ParseMarkdown(source)
	var found cursorLink
	var ok bool
	var walk func(*markdown.Node)
	walk = func(n *markdown.Node) {
		for c := n.FirstChild; c != nil && !ok; c = c.Next {
			if cursor < c.Span.Start || cursor >= c.Span.End {
				continue
			}
			raw := string(source[c.Span.Start:c.Span.End])
			switch c.Kind {
			case markdown.KindLink, markdown.KindAutolink:
				found, ok = cursorLink{raw: raw, dest: string(c.Dest())}, len(c.Dest()) > 0
			case markdown.KindWikilink:
				if t := c.Target(); t != nil && len(t.Page) > 0 {
					found, ok = cursorLink{raw: raw, dest: string(t.Page), wiki: true}, true
				}
			default:
				walk(c)
			}
		}
	}
	walk(doc.Root)
	return found, ok
}

// followLink is SPC j: the link under the editor's cursor, followed as the right-click menu's Go to
// link follows it, in Raw and in a note's Rendered view alike. Off a link it says so, and where the
// page's links are listed. On an HTML file's page, which has no cursor, it is the first link in the
// file's source (docs/decisions/editor.md#html-files-open-raw-or-simplified). In a draft (no file
// open) it does what Go to link does there: a link goes as written, a web address to the browser,
// since there is no workspace to resolve it in.
func (h *Host) followLink() {
	source := []byte(h.core.Value())
	name := untitled
	if h.file.open {
		name = h.file.path
	}
	if p := h.notePage(); p != nil && p.shownHere() {
		l, ok := firstLink(source)
		if !ok {
			h.notify(h.trf("autodoc.notice.golink.no_link_on_the_page_here_spc_l_shows_what_links", name))
			return
		}
		h.goToLink(l)
		return
	}
	l, ok := linkAt(source, h.cursorBytes())
	if !ok {
		h.notify(h.trf("autodoc.notice.golink.no_link_under_the_cursor_spc_l_shows_what_links", name))
		return
	}
	h.goToLink(l)
}

// firstLink is the first link in source, as linkAt reads one there.
func firstLink(source []byte) (cursorLink, bool) {
	doc := kind.ParseMarkdown(source)
	at := -1
	var walk func(*markdown.Node)
	walk = func(n *markdown.Node) {
		for c := n.FirstChild; c != nil && at < 0; c = c.Next {
			switch c.Kind {
			case markdown.KindLink, markdown.KindAutolink, markdown.KindWikilink:
				if _, ok := linkAt(source, c.Span.Start); ok {
					at = c.Span.Start
				}
			default:
				walk(c)
			}
		}
	}
	walk(doc.Root)
	if at < 0 {
		return cursorLink{}, false
	}
	return linkAt(source, at)
}

// goToLink opens what the link under the cursor names: the document the daemon resolves it to now
// (graph.resolve: as the index will, so a link just typed, saved or not, goes where it will lead);
// else a web or mail address in the browser, or a Markdown link's file, as the HTML pane opens
// them. A link to no document, or to several, says so.
func (h *Host) goToLink(l cursorLink) {
	who := h.authorityNow()               // the answer comes later: whoever followed the link, it opens as they act
	if !h.file.open || h.file.outside() { // in no workspace's graph: the link as written
		h.htmlLinkAs(who, l.dest)
		return
	}
	ws, from, tk := h.file.ws, h.file.path, h.ticket(nil, feature.TicketFile)
	held := h.wsHeld(ws)
	do(h, func(ctx context.Context) feature.AnswerOf[map[string]any] {
		res, err := h.call(ctx, "graph.resolve", ws, from, l.raw)
		return feature.Answered(feature.AsMap(res), err)
	}, func(a feature.AnswerOf[map[string]any]) {
		if !tk.Current() {
			return // another file opened, or another daemon, since: the link was the old file's
		}
		if held.void() {
			held.again(func() {
				if tk.Current() && !who.gated() { // a script's own is over: it acts for the workspace it began in
					h.goToLink(l)
				}
			})
			return
		}
		switch path, reason := feature.Str(a.Value, "path"), feature.Str(a.Value, "reason"); {
		case a.Err() != nil:
			h.failed("go to link", a.Err())
		case path != "" && who.gated(): // a document, opened within the script's bounds
			h.openAbsoluteAs(who, filepath.Join(h.rootOf(ws), filepath.FromSlash(path)))
		case path != "":
			h.openIn(ws, path)
		case reason == "ambiguous":
			h.notify(h.trf("autodoc.notice.golink.names_several_documents_rename_one_or_write_its", l.raw))
		case reason != "" || l.wiki:
			h.notify(h.trf("autodoc.notice.golink.names_no_document_in_this_workspace", l.raw))
		default:
			h.htmlLinkAs(who, l.dest)
		}
	})
}

// htmlLink is a link clicked in a page (the preview pane, an HTML file's own): a web or mail address goes to
// the system browser, and an address of another kind to the system's program for it, once the user said yes.
// A file: URL, or a path relative to the note (a wikilink's page, a Markdown link), opens in the editor, a
// workspace's file as that workspace's.
func (h *Host) htmlLink(href string) { h.htmlLinkAs(h.authorityNow(), href) }

// driveFile is the file a link names by its drive (C:/notes/b.md, on Windows), which reads as an address
// whose scheme is the drive's letter: the desktop's opener would run it where it is a program.
func driveFile(href string) (string, bool) {
	href = strings.TrimSpace(href)
	if i := strings.IndexAny(href, "?#"); i >= 0 {
		href = href[:i]
	}
	if file, err := url.PathUnescape(href); err == nil {
		href = file
	}
	if filepath.VolumeName(href) == "" {
		return "", false
	}
	return filepath.Clean(href), true
}

// htmlLinkAs is htmlLink as a acts. A gated script's link goes to the browser only as a web or mail
// address: any other scheme the desktop's opener would launch (an app, a script) is the user's to
// follow, as file.open_default_app is; a file opens within its bounds
// (docs/decisions/contract.md#path-commands-run-within-the-workspace).
func (h *Host) htmlLinkAs(a authority, href string) {
	if file, ok := driveFile(href); ok {
		h.openLinked(a, file)
		return
	}
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil || href == "" {
		return
	}
	scheme := strings.ToLower(u.Scheme)
	if a.gated() && scheme != "" && scheme != "file" && scheme != "http" && scheme != "https" && scheme != "mailto" {
		h.notify(fmt.Sprintf("%s is the user's to follow: a script may not", href))
		return
	}
	switch scheme {
	case "file":
		// golib's reader names the OS path: a drive's file:///C:/x and a share's file://server/x on
		// Windows, where the URL's path alone is /C:/x. A fragment or query names a place in the file.
		file := strings.TrimSpace(href)
		if i := strings.IndexAny(file, "?#"); i >= 0 {
			file = file[:i]
		}
		p, err := paths.FromURL(file)
		if err != nil {
			h.notify(fmt.Sprintf("%s names no file on this computer", href))
			return
		}
		h.openLinked(a, string(p))
		return
	case "":
	case "http", "https", "mailto":
		h.openAddress(href)
		return
	default: // whichever program this system has for it, with what the address tells it: a note may be from anywhere
		h.ask(feature.Question{
			Title: h.tr("autodoc.question.link.open_with_another_program"),
			Text:  h.trf("autodoc.question.link.another_program_gets_the_address", askedAddress(href)),
			Yes:   h.tr("autodoc.question.link.open"), No: h.tr("autodoc.question.link.dont_open"),
			OnYes: func() { h.openAddress(href) },
		})
		return
	}
	if u.Path == "" {
		return // a fragment of this note
	}
	full := h.diskPath()
	if full == "" {
		h.notify(h.tr("autodoc.notice.htmlpane.the_note_is_not_on_disk_yet_save_it_then_its_lin"))
		return
	}
	p := filepath.Join(filepath.Dir(full), filepath.FromSlash(u.Path))
	if filepath.IsAbs(filepath.FromSlash(u.Path)) {
		p = filepath.FromSlash(u.Path)
	}
	if filepath.Ext(p) == "" {
		p += ".md" // a wikilink names its page without the extension
	}
	h.openLinked(a, p)
}

// askedAddress is an address, or a file in another computer's share, as a question about a link shows it. Where
// it goes is whole: its scheme and its host, the computer and its share. What is before the host (a user's name,
// which can read as another host) and what comes after it are shortened in their middle, so that the question's
// answers stay on the screen. What isn't printed, and could break the line or turn it round, is a "·".
func askedAddress(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '·'
	}, strings.TrimSpace(s))
	to, rest := "", s
	if share := filepath.VolumeName(s); len(share) > len("C:") {
		to, rest = cutMiddle(share, 340), s[len(share):] // the longest there are: a computer of 253, a share of 80
	} else if scheme, after, ok := strings.Cut(s, "://"); ok {
		end := strings.IndexAny(after, "/?#")
		if end < 0 {
			end = len(after)
		}
		user, host := "", after[:end]
		if at := strings.LastIndexByte(host, '@'); at >= 0 {
			user, host = cutMiddle(host[:at], 40)+"@", host[at+1:]
		}
		to, rest = cutMiddle(scheme, 40)+"://"+user+cutMiddle(host, 260), after[end:]
	}
	return to + cutMiddle(rest, 200)
}

// openAddress hands a link's address to the desktop's opener.
func (h *Host) openAddress(href string) {
	do(h, func(ctx context.Context) error { return h.browser(ctx, href) }, func(err error) {
		if err != nil {
			h.failed(h.trf("autodoc.notice.htmlpane.open", href), err)
		}
	})
}

// openLinked opens the file a link names, in the editor. One in another computer's share, on Windows, is asked
// about first, as Windows signs in there by itself; not when the open file is in that share too.
func (h *Host) openLinked(a authority, file string) {
	share := filepath.VolumeName(file) // a drive's is two characters, a share's \\host\share; none on other systems
	if a.gated() || len(share) <= len("C:") || strings.EqualFold(share, filepath.VolumeName(h.diskPath())) {
		h.openAbsoluteAs(a, file)
		return
	}
	h.ask(feature.Question{
		Title: h.tr("autodoc.question.link.open_from_another_computer"),
		Text:  h.trf("autodoc.question.link.signs_in_to_the_other_computer", askedAddress(file)),
		Yes:   h.tr("autodoc.question.link.open"), No: h.tr("autodoc.question.link.dont_open"),
		OnYes: func() { h.openAbsoluteAs(a, file) },
	})
}
