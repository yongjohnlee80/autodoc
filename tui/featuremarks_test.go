package tui

import (
	"strings"
	"testing"

	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// marks is what the page's buffer has allMarks, by line: its signs' roles, its ranges' and its notes'.
func marksOf(r *running, n int) string {
	return onLoop(r, func() string {
		b := r.h.bufferNumbered(n)
		if b == nil {
			return "closed"
		}
		var out []string
		for ln := range strings.Split(b.buf.Value(), "\n") {
			m := b.buf.MarksAt(ln)
			for _, s := range m.Signs {
				out = append(out, "sign "+s.Role)
			}
			for _, x := range m.Ranges {
				out = append(out, "range "+x.Role)
			}
			for _, x := range m.Notes {
				out = append(out, "note "+x.Text)
			}
		}
		return strings.Join(out, ", ")
	})
}

var someMarks = feature.Marks{
	Gutter: []feature.GutterMark{{Line: 0, Sign: "E", Role: feature.RoleError}},
	Ranges: []feature.RangeMark{{From: feature.Pos{Col: 1}, To: feature.Pos{Col: 2}, Role: feature.RoleWarning}},
	Inline: []feature.InlineMark{{Line: 0, Text: "a note here", Role: feature.RoleError}},
}

const allMarks = "sign error, range warning, note a note here"

// TestMarksAreOfTheBufferTheyWereMadeFor: set for the file and the text an event told of. Refused for text
// changed since, in the typing pause too, for an edit undone, for another file or kind, and for a buffer
// closed. A draft's marks go when it is saved as a file, a file's when its workspace is renamed.
func TestMarksAreOfTheBufferTheyWereMadeFor(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "abc\n", "b.md", "b\n")})
	r, _ := watched(t, NewSession(d.sock, nil))
	openIn(r, "ka", "a.md")
	r.waitWithin(t, "a.md", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == "a.md" })
	})
	type told struct {
		b feature.Buffer
		v uint64
	}
	now := func() told {
		return onLoop(r, func() told {
			_, v, _ := core{r.h}.BufferText(r.h.active.n)
			return told{r.h.bufferAs(r.h.active), v}
		})
	}
	set := func(at told, m feature.Marks) bool {
		return onLoop(r, func() bool { return core{r.h}.SetMarks("test", at.b, at.v, m) })
	}
	at := now()
	if at.b.Abs == "" || !set(at, someMarks) || marksOf(r, at.b.N) != allMarks {
		t.Fatalf("set for %+v: %q", at, marksOf(r, at.b.N))
	}
	noPath := at
	noPath.b.Abs = ""
	if !set(noPath, someMarks) {
		t.Error("refused for a path that has become known")
	}
	for what, change := range map[string]func(b *feature.Buffer){
		"another file":   func(b *feature.Buffer) { b.Ref.Path = "b.md" },
		"another kind":   func(b *feature.Buffer) { b.Kind = r.h.kindOf(&openedFile{hint: "x.go"}) },
		"another buffer": func(b *feature.Buffer) { b.N = 99 },
	} {
		if as := at; true {
			change(&as.b)
			if as.b == at.b || set(as, feature.Marks{}) {
				t.Errorf("%s: %+v was taken for %+v", what, as.b, at.b)
			}
		}
	}
	typeHere(r, "x")
	if set(at, feature.Marks{}) {
		t.Error("marks for the text before the edit were taken, in its pause")
	}
	onLoop(r, func() bool { r.h.core.Undo(); return true })
	if set(at, feature.Marks{}) || marksOf(r, at.b.N) != allMarks {
		t.Errorf("after the edit and its undo: %q", marksOf(r, at.b.N))
	}
	renamedOn(t, r, anotherClient(t, d.sock), "ka", "kb")
	r.waitWithin(t, "renamed", daemonWait, func() bool { return onLoop(r, func() bool { return r.h.file.ws == "kb" }) })
	if got := marksOf(r, at.b.N); got != "" || set(at, someMarks) {
		t.Errorf("its workspace renamed, it is another file and has the marks %q", got)
	}
	at = now()
	if !set(at, someMarks) {
		t.Error("refused for the file as it is now")
	}
	onLoop(r, func() bool { r.h.file.dirty = false; r.h.closeFile(); return true })
	if set(at, someMarks) {
		t.Error("marks were set on a closed buffer")
	}
}

// TestMarksGoWithTheFolderTheyWereMadeIn: a workspace whose folder is another gives its files other paths, and
// their marks go. That holds for marks made before the path was known, set before it was or after. And marks
// set for the new path never stand beside another feature's for the old one.
func TestMarksGoWithTheFolderTheyWereMadeIn(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "abc\n")})
	r, _ := watched(t, NewSession(d.sock, nil))
	openIn(r, "ka", "a.md")
	r.waitWithin(t, "a.md", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == "a.md" && r.h.wsListing == 0 })
	})
	n := onLoop(r, func() int { return r.h.active.n })
	other := feature.Marks{Gutter: []feature.GutterMark{{Line: 0, Sign: "W", Role: feature.RoleWarning}}}
	// on the loop: the workspaces listed with ka in root, and the marks there are then
	in := func(root string, tell bool) {
		list := append([]wsInfo(nil), r.h.workspaces.All()...)
		for i := range list {
			list[i].root = root
		}
		if tell {
			r.h.showWorkspaceRows(list)
		} else {
			r.h.workspaces.Reset(list)
		}
	}
	set := func(owner string, b feature.Buffer, m feature.Marks) bool {
		return core{r.h}.SetMarks(owner, b, r.h.active.buf.Changes(), m)
	}
	one, two := t.TempDir(), t.TempDir()
	for what, step := range map[string]func() bool{
		"set when the path was known": func() bool {
			in("", true)
			b := r.h.bufferAs(r.h.active)
			in(one, true)
			return b.Abs == "" && set("test", b, someMarks)
		},
		"set before the path was known": func() bool {
			in("", true)
			b := r.h.bufferAs(r.h.active)
			ok := b.Abs == "" && set("test", b, someMarks)
			in(one, true)
			return ok
		},
	} {
		if !onLoop(r, step) || marksOf(r, n) != allMarks {
			t.Errorf("%s: %q", what, marksOf(r, n))
		}
		onLoop(r, func() bool { in(two, true); return true })
		if got := marksOf(r, n); got != "" {
			t.Errorf("%s, and the folder another since: the file has the marks %q", what, got)
		}
	}
	if !onLoop(r, func() bool {
		in(one, true)
		ok := set("test", r.h.bufferAs(r.h.active), someMarks)
		in(two, false) // not told of yet
		return ok && set("another", r.h.bufferAs(r.h.active), other)
	}) || marksOf(r, n) != "sign warning" {
		t.Errorf("two features' marks, the first's for the old folder: %q", marksOf(r, n))
	}
}

// TestADraftsMarksGoWhenItIsAFile: saved under a name, it is another file, though its text is not read again:
// it was typed in as it was written.
func TestADraftsMarksGoWhenItIsAFile(t *testing.T) {
	t.Parallel()
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.md", "abc\n")})
	sess, g := NewSession(d.sock, nil), &held{}
	sess.SetBeforeCall(g.wait)
	r, _ := watched(t, sess)
	typeHere(r, "abc")
	n := onLoop(r, func() int {
		b := r.h.active
		if !(core{r.h}).SetMarks("test", r.h.bufferAs(b), b.buf.Changes(), someMarks) {
			t.Error("refused for a draft")
		}
		return b.n
	})
	g.shut("doc.write")
	onLoop(r, func() bool { r.h.nameDraft(nil); r.h.createFile("n.md"); return true })
	typeHere(r, "+")
	if got := marksOf(r, n); got != allMarks {
		t.Fatalf("the draft has %q", got)
	}
	g.open("doc.write")
	r.waitWithin(t, "the draft a file, its marks gone", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.active.n == n && r.h.file.path == "n.md" }) && marksOf(r, n) == ""
	})
}

// TestAProductsPageDrawsMarks: with the column of signs it asks for. AutoDoc's own page has none.
func TestAProductsPageDrawsMarks(t *testing.T) {
	d := startManaged(t, map[string]string{"ka": fileDir(t, "a.txt", "abc\n")})
	p := standInProduct(t)
	p.SignColumn = true
	r := runTUI(t, NewSession(d.sock, nil).As(p.Name).NoOlder(), productOptions(Options{}, p))
	r.waitWithin(t, "ka entered", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.entered && len(r.h.files.Paths) > 0 && r.h.wsListing == 0 })
	})
	openIn(r, "ka", "a.txt")
	r.waitWithin(t, "a.txt", daemonWait, func() bool {
		return onLoop(r, func() bool { return r.h.file.open && r.h.file.path == "a.txt" })
	})
	onLoop(r, func() bool {
		b := r.h.active
		return core{r.h}.SetMarks("test", r.h.bufferAs(b), b.buf.Changes(), someMarks)
	})
	r.s.WaitForText(t, "abc  a note here")
	r.s.WaitForText(t, "E  abc")
	for _, role := range []string{feature.RoleError, feature.RoleBreakpoint, feature.RoleWarning, feature.RoleInfo, feature.RoleHint,
		feature.RoleRemoved, feature.RoleChanged, feature.RoleAdded} {
		n := 0
		for _, m := range markRoles() {
			if m.Name == role {
				n++
			}
		}
		if n != 1 {
			t.Errorf("the role %q has %d looks", role, n)
		}
	}
	own := runTUI(t, NewSession(d.sock, nil), Options{Workspace: "ka"})
	if g := onLoop(own, func() int { return own.h.editor.(interface{ GutterWidth() int }).GutterWidth() }); g != 0 {
		t.Errorf("AutoDoc's own page has a gutter of %d", g)
	}
}
