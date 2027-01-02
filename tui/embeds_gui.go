//go:build gui

package tui

import (
	"cmp"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/yongjohnlee80/golib/gui"
	guidecl "github.com/yongjohnlee80/golib/gui/decl"
	guiwidget "github.com/yongjohnlee80/golib/gui/widget"
	tuidecl "github.com/yongjohnlee80/golib/tui/decl"

	"github.com/yongjohnlee80/autodoc/core/export"
	"github.com/yongjohnlee80/autodoc/core/lab"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// A NOTE'S EMBEDS IN THE RENDERED VIEW, under --gui. In the note editor (NoteRenderer), a line that
// holds only an image, ![title](flow.mmd), ![title](sales.chart.json) or ![title](data.csv), alone
// in its paragraph as the page's parser reads it (export.EmbedLines), is drawn as if the file were
// written there: a Mermaid diagram as a mermaid fence and a Vega-Lite chart as a vega-lite fence,
// each drawn natively as golib draws one (a chart golib does not draw is a short notice, not its
// spec: chartNotice), and
// a table as a Markdown table of literal cells, laid out natively by golib's own renderer. The file
// is read as the HTML preview reads it (export.EmbedMarkdown). The line stays the note's: while
// typing on it, it is its source, editable, and a click on what it draws puts the cursor on it.
//
// A ```csv fence is drawn as that table too, off the cursor, once its closing fence is written.
//
// Whether an image is alone depends on the lines around it, and the editor keeps the layout of a
// block wholly before an edit while the blocks before it are unchanged. So the paragraph's shape is
// in its blocks: an image alone is a block of its line, and a line holding only an image in a
// paragraph of more lines makes the paragraph one block. An edit that changes which it is changes
// the blocks there, and the editor lays the line out again.

// NoteEmbeds is the file of the note that each of the page's splits shows, which the host tells it as each
// document opens (Options.NoteFile), and the split's renderer reads.
type NoteEmbeds struct {
	notes sync.Map // a split's id to its note's file, string to string
	tr    atomic.Pointer[func(id string, args ...any) string]
}

// SetNote is the host's NoteFile: the file on disk of the note that split shows, "" for none.
func (n *NoteEmbeds) SetNote(split, path string) { n.notes.Store(split, path) }

// SetTranslator is the host's NoteTranslator: its trf, which the Rendered view's notices are
// composed in. Until it is told, they are English.
func (n *NoteEmbeds) SetTranslator(trf func(id string, args ...any) string) { n.tr.Store(&trf) }

// trf is the host's trf once it is told (SetTranslator), else English.
func (n *NoteEmbeds) trf(id string, args ...any) string {
	if f := n.tr.Load(); f != nil && *f != nil {
		return (*f)(id, args...)
	}
	return inEnglish{}.Trf(id, args...)
}

// file is the file of the note that split shows.
func (n *NoteEmbeds) file(split string) string {
	p, _ := n.notes.Load(split)
	file, _ := p.(string)
	return file
}

// GUIStyle is the window's native style for AutoDoc's layout: golib's, opts added, with the note
// editor's renderer (NoteRenderer) drawing the open note's embeds, which notes is told. main.qml's
// note editor declares NoteRenderer, which golib's style alone has no renderer for: a window
// running AutoDoc's layout takes its style from here, or its note editor has no Rendered view.
func GUIStyle(notes *NoteEmbeds, opts ...guidecl.NativeOption) tuidecl.Style {
	note := guidecl.WithRendererFor(feature.NoteRendererKind, noteRenderer(notes))
	return guidecl.Native(append([]guidecl.NativeOption{note, guidecl.WithMarkdownOptions(guiwidget.WithHideMetadata())}, opts...)...)
}

// noteRenderer is the note editor's renderer as GUIStyle installs it: notes' embeds, drawn through
// golib's native chain with AutoDoc's notice for a chart it declines.
func noteRenderer(notes *NoteEmbeds) func(tuidecl.RendererSpec) guiwidget.Renderer {
	return notes.Renderer(nativeDiagrams(notes.trf))
}

// Renderer makes the note editor's renderer for its NoteRenderer declaration (NoteRendererKind):
// golib's Markdown renderer with its settings, drawing the open note's embeds, its diagrams and the
// embeds' through chain.
func (n *NoteEmbeds) Renderer(chain guiwidget.Diagrammer) func(tuidecl.RendererSpec) guiwidget.Renderer {
	return func(s tuidecl.RendererSpec) guiwidget.Renderer {
		var m tuidecl.MarkdownSpec
		split := ""
		switch spec := s.(type) {
		case feature.NoteRendererSpec:
			m, split = spec.MarkdownSpec, spec.Split
		case tuidecl.MarkdownSpec:
			m = spec
		}
		opts := []guiwidget.MarkdownOption{guiwidget.WithCodeLanguages(m.SourceLanguages), guiwidget.WithHideMetadata()}
		if m.HeadingScale > 0 {
			opts = append(opts, guiwidget.WithHeadingScale(m.HeadingScale))
		}
		if m.Mermaid {
			opts = append(opts, guiwidget.WithDiagrams(chain))
		}
		return &embedRenderer{MarkdownRenderer: guiwidget.NewMarkdownRenderer(opts...), notes: n, split: cmp.Or(split, feature.FirstSplit), diagrams: chain,
			retries: &embedRetries{delays: embedRetryDelays}}
	}
}

// embedRenderer is golib's MarkdownRenderer with an embed line, off the cursor, drawn as its file.
type embedRenderer struct {
	*guiwidget.MarkdownRenderer
	notes    *NoteEmbeds
	split    string               // whose editor it draws
	diagrams guiwidget.Diagrammer // an embedded diagram's, whatever the declaration's mermaid flag
	// alone are the lines Blocks last found holding an image alone, with their text then: the
	// editor lays blocks out from the lines it split them from
	alone   map[int]aloneEmbed
	joined  map[guiwidget.Block]bool // the paragraphs Blocks last made one block
	images  decodedImages            // the images drawn, decoded once per file (labcells_gui.go)
	retries *embedRetries            // the embeds whose file did not read, laid out again later (embedretry_gui.go)
}

type aloneEmbed struct{ text, dest string }

// Blocks are golib's, with a line holding an image alone a block of its own, and a paragraph of more
// lines holding an image on a line of its own one block: the paragraphs are found once, and golib's
// blocks are joined in one pass, so a note of many such paragraphs costs no more than its length.
func (r *embedRenderer) Blocks(lines []string, from, to int) []guiwidget.Block {
	blocks := r.MarkdownRenderer.Blocks(lines, 0, len(lines))
	r.alone, r.joined = nil, nil
	var joins []guiwidget.Block // in order: EmbedLines walks the source in order
	for _, e := range export.EmbedLines([]byte(strings.Join(lines, "\n"))) {
		switch {
		case e.Alone:
			if r.alone == nil {
				r.alone = map[int]aloneEmbed{}
			}
			r.alone[e.Line] = aloneEmbed{text: lines[e.Line], dest: e.Dest}
		case len(joins) == 0 || joins[len(joins)-1].From != e.From: // a paragraph's first such line
			joins = append(joins, guiwidget.Block{From: e.From, To: e.To})
		}
	}
	blocks, r.joined = joinRuns(blocks, joins)
	var out []guiwidget.Block
	for _, b := range blocks {
		if b.To > from && b.From < to {
			out = append(out, guiwidget.Block{From: max(b.From, from), To: min(b.To, to)})
		}
	}
	return out
}

// joinRuns makes each of joins (in order) one block where golib has its lines as blocks of one
// line each, in one pass over blocks; joined are those it made.
func joinRuns(blocks, joins []guiwidget.Block) (out []guiwidget.Block, joined map[guiwidget.Block]bool) {
	if len(joins) == 0 {
		return blocks, nil
	}
	out = make([]guiwidget.Block, 0, len(blocks))
	k := 0
	for i := 0; i < len(blocks); {
		for k < len(joins) && joins[k].From < blocks[i].From {
			k++
		}
		if k < len(joins) && joins[k].From == blocks[i].From {
			j := i
			for j < len(blocks) && blocks[j].To <= joins[k].To && blocks[j].To-blocks[j].From == 1 {
				j++
			}
			if j-i > 1 && blocks[j-1].To == joins[k].To {
				if joined == nil {
					joined = map[guiwidget.Block]bool{}
				}
				out, joined[joins[k]] = append(out, joins[k]), true
				i, k = j, k+1
				continue
			}
		}
		out = append(out, blocks[i])
		i++
	}
	return out, joined
}

// LayOut lays block b out: an embed line off the cursor as its file, a joined paragraph line by
// line, anything else as golib does.
func (r *embedRenderer) LayOut(b guiwidget.Block, lines []string, width float32, inside bool, t *gui.TextShaper, th guiwidget.Theme, host guiwidget.DiagramHost) guiwidget.BlockLayout {
	if r.joined[b] {
		return r.layLines(b, lines, width, inside, t, th, host)
	}
	if !inside {
		if note, files := r.cellOutputs(lines, b); len(files) > 0 {
			return r.layCell(b, lines, note, files, width, t, th, host)
		}
		if pic, ok := r.embeddedImage(lines, b, width); ok {
			return guiwidget.BlockLayout{Picture: pic, PictureSize: pic.size, Height: pic.size.H}
		}
		if md, ok := r.embedded(lines, b); ok {
			return r.layEmbed(b, md, width, t, th, host)
		}
		if md, ok := csvFence(lines, b); ok {
			return r.layEmbed(b, md, width, t, th, host)
		}
		r.retryUnread(lines, b, host)
	}
	return r.MarkdownRenderer.LayOut(b, lines, width, inside, t, th, host)
}

// layLines lays a joined paragraph out as golib lays each of its lines, one under another.
func (r *embedRenderer) layLines(b guiwidget.Block, lines []string, width float32, inside bool, t *gui.TextShaper, th guiwidget.Theme, host guiwidget.DiagramHost) guiwidget.BlockLayout {
	var out guiwidget.BlockLayout
	for ln := b.From; ln < b.To; ln++ {
		one := r.MarkdownRenderer.LayOut(guiwidget.Block{From: ln, To: ln + 1}, lines, width, inside, t, th, host)
		for _, ll := range one.Lines {
			ll.Y += out.Height
			out.Lines = append(out.Lines, ll)
		}
		out.Height += one.Height
	}
	return out
}

// aloneAt is the destination of the image block b holds alone in its paragraph, and the open note,
// when b is such a line of the open note.
func (r *embedRenderer) aloneAt(lines []string, b guiwidget.Block) (note, dest string, ok bool) {
	ln := b.From
	e, ok := r.alone[ln]
	if !ok || b.To-b.From != 1 || ln >= len(lines) || lines[ln] != e.text {
		return "", "", false
	}
	note = r.notes.file(r.split)
	return note, e.dest, note != ""
}

// embedded is the Markdown drawn for block b when it is a line holding an image alone in its
// paragraph, of the open note, and the file is one the Rendered view draws.
func (r *embedRenderer) embedded(lines []string, b guiwidget.Block) (string, bool) {
	note, dest, ok := r.aloneAt(lines, b)
	if !ok {
		return "", false
	}
	md, _, ok := noteEmbed(note, dest) // a file too large: its link, as ever (noteembeds.go)
	if ok {
		r.retries.read(note, dest)
	}
	return md, ok
}

// retryUnread has block b laid out again later when it is a line holding alone an embed the
// Rendered view draws, of the open note, whose file did not read as it was laid out now: it is
// drawn as its link meanwhile (embedretry_gui.go).
func (r *embedRenderer) retryUnread(lines []string, b guiwidget.Block, host guiwidget.DiagramHost) {
	note, dest, ok := r.aloneAt(lines, b)
	// only a destination the exporter would read: a remote, absolute or escaping link is refused
	// without a read, so nothing a retry waits for can change
	if ok && ((decodesImage(dest) && export.IsImageEmbed(dest)) || export.IsMarkdownEmbed(dest)) {
		r.retries.ask(host, b, note, dest)
	}
}

// csvFence is the table a ```csv fence, block b, is drawn as: its rows as a .csv embed's
// (export.CSVMarkdown). Only a whole fence, its closing fence written (closedFence), is: one being
// typed, or clipped, stays code, as does one that is not CSV.
func csvFence(lines []string, b guiwidget.Block) (string, bool) {
	info, code, ok := closedFence(lines, b)
	if !ok || lab.FenceLang(info) != "csv" {
		return "", false
	}
	return export.CSVMarkdown([]byte(code), embedTableRows)
}

// embeddedImage is the picture of block b when it is a line holding an image alone in its paragraph,
// of the open note, and the file is an image the Rendered view decodes.
func (r *embedRenderer) embeddedImage(lines []string, b guiwidget.Block, width float32) (imagePicture, bool) {
	note, dest, ok := r.aloneAt(lines, b)
	if !ok {
		return imagePicture{}, false
	}
	pic, ok := r.image(note, dest, width)
	if ok {
		r.retries.read(note, dest)
	}
	return pic, ok
}

// layEmbed lays the embed of block b out as md, the Markdown its file stands for, drawn as the
// block's picture: the line's source identity and clicks stay the line's. A diagram or a chart is
// asked of the window's host for this block, as a mermaid or vega-lite fence's is; while it is not
// ready, or when it is declined (a chart that is not JSON), md is laid out as golib lays it, the
// source as code.
func (r *embedRenderer) layEmbed(b guiwidget.Block, md string, width float32, t *gui.TextShaper, th guiwidget.Theme, host guiwidget.DiagramHost) guiwidget.BlockLayout {
	if lang, src, ok := diagramSource(md); ok && host != nil && r.diagrams != nil {
		a := host.Diagram(r.diagrams, b, guiwidget.DiagramRequest{Lang: lang, Src: src, Width: width, Scale: t.Scale(), Theme: th})
		if a.State != guiwidget.Declined && a.Pic != nil {
			return guiwidget.BlockLayout{Picture: a.Pic, PictureSize: a.Size, Height: a.Size.H}
		}
	}
	// no host: the lines are not the buffer's, so no diagram is asked for them
	injected := strings.Split(md, "\n")
	bl := r.MarkdownRenderer.LayOut(guiwidget.Block{From: 0, To: len(injected)}, injected, width, false, t, th, nil)
	return guiwidget.BlockLayout{Picture: laidBlock{bl: bl, width: width}, PictureSize: gui.Size{W: width, H: bl.Height}, Height: bl.Height}
}

// diagramSource is the language and source of md when it is a diagram's or a chart's fence, as
// export.EmbedMarkdown writes one.
func diagramSource(md string) (lang, src string, ok bool) {
	lines := strings.Split(md, "\n")
	lang = strings.TrimLeft(lines[0], "`")
	if (lang != "mermaid" && lang != "vega-lite") || len(lines) <= 2 {
		return "", "", false
	}
	return lang, strings.Join(lines[1:len(lines)-1], "\n"), true
}

// laidBlock paints a block golib laid out, as the editor paints its blocks: its ground, then each
// line's marks and text, then its picture under them.
type laidBlock struct {
	bl    guiwidget.BlockLayout
	width float32
}

func (v laidBlock) Paint(c gui.Canvas) {
	if v.bl.Background.A > 0 {
		c.FillRect(gui.Rect{W: v.width, H: v.bl.Height}, gui.Solid(v.bl.Background))
	}
	var below float32
	for _, ll := range v.bl.Lines {
		at := gui.Pt(0, ll.Y)
		for _, m := range ll.Marks {
			c.FillRect(gui.Rect{X: at.X + m.Rect.X, Y: at.Y + m.Rect.Y, W: m.Rect.W, H: m.Rect.H}, gui.Solid(m.Color))
		}
		ll.Para.Paint(c, at, ll.Spans)
		below = ll.Y + ll.Para.Height
	}
	if v.bl.Picture != nil {
		v.bl.Picture.Paint(c.Sub(gui.Rect{Y: below, W: v.bl.PictureSize.W, H: v.bl.PictureSize.H}))
	}
}
