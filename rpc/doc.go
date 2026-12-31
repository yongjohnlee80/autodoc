package rpc

import (
	"context"
	"fmt"
	"path/filepath"

	golibrpc "github.com/yongjohnlee80/golib/server/rpc"
	"github.com/yongjohnlee80/golib/vfs"

	"github.com/yongjohnlee80/autodoc/core/diagram"
	"github.com/yongjohnlee80/autodoc/core/docs"
	"github.com/yongjohnlee80/autodoc/core/kind"
	"github.com/yongjohnlee80/autodoc/core/module"
	"github.com/yongjohnlee80/autodoc/core/outline"
	"github.com/yongjohnlee80/autodoc/core/schema"
)

// THE DOCUMENTS — a workspace's files, read and written at a version. doc.read_raw and
// doc.write_raw are doc.read and doc.write on an HTML file's own bytes, where the plain verbs give
// its derived text and refuse a write (core/docs ReadRaw, WriteRaw).

type (
	docPath struct {
		Workspace string `param:"workspace"`
		Path      string `param:"path"`
	}
	docRead struct {
		Workspace string `param:"workspace"`
		Path      string `param:"path"`
		UID       string `param:"uid,optional" doc:"who the workspace is to be (workspace.list's uid): refused, with nothing read or written, when the name is another's by now"`
	}
	docWrite struct {
		Workspace string `param:"workspace"`
		Path      string `param:"path"`
		Content   []byte `param:"content" doc:"binary, or a string"`
		Version   string `param:"version" doc:"the version read; \"\" to create the file"`
		UID       string `param:"uid,optional" doc:"who the workspace is to be (workspace.list's uid): refused, with nothing read or written, when the name is another's by now"`
	}
	docValidate struct {
		Workspace string `param:"workspace"`
		Path      string `param:"path"`
		Content   []byte `param:"content" doc:"the text, saved or not"`
	}
	docRename struct {
		Workspace string `param:"workspace"`
		From      string `param:"from"`
		To        string `param:"to"`
	}
	docRemove struct {
		Workspace string `param:"workspace"`
		Path      string `param:"path"`
		Version   string `param:"version" doc:"the version read"`
	}
)

type contentJSON struct {
	Content []byte `json:"content"`
	Version string `json:"version"`
}

type versionJSON struct {
	Version string `json:"version"`
}

type outlineJSON struct {
	Version  string        `json:"version"`
	Headings []headingJSON `json:"headings"`
}

type headingJSON struct {
	ID    string `json:"id"`
	Level int    `json:"level"`
	Text  string `json:"text"`
	Line  int    `json:"line"`
	Byte  int    `json:"byte"`
}

type diagnosticsJSON struct {
	Diagnostics []diagnosticJSON `json:"diagnostics"`
}

// expected refuses w when it is not the workspace a request is meant for, uid, before any work: the name
// it gave has passed to another since. The client's next step is the one for a name nobody has, to list the
// workspaces again, so it is the same answer. "" names no one, and w serves.
func expected(w Workspace, uid string) error {
	if uid == "" {
		return nil
	}
	if i, ok := w.(identified); ok && i.UID() == uid {
		return nil
	}
	return errNoSuchWorkspace
}

func (s *Server) docVerbs() []module.Verb {
	agent, user, ws := module.AudienceAgent, module.AudienceUser, module.ScopeWorkspace
	read := func(c module.Contract, raw bool) module.Verb {
		return module.Handle(c, func(ctx context.Context, p docRead) (*contentJSON, error) {
			w := workspaceOf(ctx)
			if err := expected(w, p.UID); err != nil {
				return nil, err
			}
			read := w.Docs().Read
			if raw {
				read = w.Docs().ReadRaw
			}
			d, err := read(ctx, p.Path)
			if err != nil {
				return nil, err
			}
			return &contentJSON{Content: d.Content, Version: string(d.Version)}, nil
		})
	}
	write := func(c module.Contract, raw bool) module.Verb {
		return module.Handle(c, func(ctx context.Context, p docWrite) (*versionJSON, error) {
			w := workspaceOf(ctx)
			if err := expected(w, p.UID); err != nil {
				return nil, err
			}
			v, err := s.writeDoc(ctx, w, p.Path, p.Content, vfs.Version(p.Version), raw)
			if err != nil {
				return nil, err
			}
			return &versionJSON{Version: string(v)}, nil
		})
	}
	readErrs := []int64{CodeNoSuchWorkspace, CodeNotFound, CodeUnsupported, golibrpc.CodeAccessDenied, CodeFileRefused}
	writeErrs := []int64{CodeNoSuchWorkspace, CodeNotFound, CodeConflict, CodeCommitted, CodeUnsupported, golibrpc.CodeAccessDenied, CodeFileRefused}
	return []module.Verb{
		read(module.Contract{Verb: "doc.read", Effect: module.EffectRead, Since: 1, Scope: ws, Audience: agent, Result: "{content, version}", Errors: readErrs,
			Doc: "The file's text and its version. A format a build derives (PDF, DOCX) answers its derived Markdown, read-only; when that is longer than one answer carries, it is cut at a paragraph's end and its last line, after a --- rule, begins [autodoc: truncated]: that line is AutoDoc's, not the document's."}, false),
		read(module.Contract{Verb: "doc.read_raw", Effect: module.EffectRead, Since: 19, Scope: ws, Audience: agent, Result: "{content, version}", Errors: readErrs,
			Doc: "doc.read on an HTML file's own bytes, where doc.read gives its derived text."}, true),
		write(module.Contract{Verb: "doc.write", Effect: module.EffectWrite, Since: 1, Scope: ws, Audience: user, Result: "{version}", Errors: writeErrs,
			Doc: "Writes the file at version; a stale version is a conflict."}, false),
		write(module.Contract{Verb: "doc.write_raw", Effect: module.EffectWrite, Since: 19, Scope: ws, Audience: user, Result: "{version}", Errors: writeErrs,
			Doc: "doc.write on an HTML file's own bytes, which doc.write refuses."}, true),
		// doc.outline is a saved file's headings, with the version they were read at, for a client
		// to navigate by (docs/decisions/search.md#outline-breadcrumbs-and-previews). A document of
		// another kind has none.
		module.Handle(module.Contract{Verb: "doc.outline", Effect: module.EffectRead, Since: 8, Scope: ws, Audience: agent,
			Result: "{version, headings: [{id, level, text, line, byte}]}", Errors: readErrs,
			Doc: "A Markdown file's headings in order, with the version they were read at; other kinds have none."},
			func(ctx context.Context, p docPath) (*outlineJSON, error) {
				w := workspaceOf(ctx)
				d, err := w.Docs().Read(ctx, p.Path)
				if err != nil {
					return nil, err
				}
				k := kind.Markdown
				if w.Index() != nil {
					k = w.Index().Kind(p.Path) // a derived document's text outlines as the Markdown it is
				}
				hs := outline.Read(d.Content, k, "").Headings()
				out := &outlineJSON{Version: string(d.Version), Headings: make([]headingJSON, len(hs))}
				for i, h := range hs {
					out.Headings[i] = headingJSON{ID: h.ID, Level: h.Level, Text: h.Text, Line: h.Line, Byte: h.Byte}
				}
				return out, nil
			}),
		// doc.validate checks a file's text, saved or not, against the workspace's frontmatter
		// schema with the validator the indexer uses (docs/decisions/search.md#frontmatter-schemas). Only
		// Markdown has frontmatter.
		module.Handle(module.Contract{Verb: "doc.validate", Effect: module.EffectRead, Since: 8, Scope: ws, Audience: agent,
			Result: "{diagnostics: [{field, line, rule, message}]}", Errors: []int64{CodeNoSuchWorkspace},
			Doc: "The text's frontmatter checked against the workspace's schema (with a version 2 schema, against its document type's fields; a type the schema does not name is rule unknown_type); only Markdown has frontmatter. A task in a todo store is checked by the todo format instead: rule todo-malformed for a file it can't read, todo-<code> for each errors[] entry. Each fenced mermaid diagram the viewer can't draw is rule mermaid, at the line of what golib's parser refused or found malformed, field empty. A path the schema exempts gets no diagnostic."},
			func(ctx context.Context, p docValidate) (*diagnosticsJSON, error) {
				w := workspaceOf(ctx)
				if len(p.Content) > docs.MaxSize {
					return nil, docs.ErrTooLarge
				}
				var sch *schema.Schema
				sch, _, _ = w.FrontmatterSchema()
				var ds []schema.Diagnostic
				switch idx := w.Index(); {
				case idx == nil:
					ds = sch.ValidateFile(p.Content).Diagnostics
					if !sch.Exempts(p.Path) { // its diagrams too, as the index checks them
						ds = append(ds, diagram.Diagnostics(kind.ParseMarkdown(p.Content))...)
					}
				case idx.Kind(p.Path).Traits().Frontmatter:
					// as the index checks the path: a task in a todo store by its todo format
					// (docs/decisions/todos.md#tasks-are-checked-by-the-todo-format)
					ds = idx.ValidateDocument(p.Path, p.Content, sch).Diagnostics
				}
				return &diagnosticsJSON{Diagnostics: diagnosticsOf(ds)}, nil
			}),
		module.Handle(module.Contract{Verb: "doc.rename", Effect: module.EffectWrite, Since: 1, Scope: ws, Audience: user,
			Errors: []int64{CodeNoSuchWorkspace, CodeNotFound, CodeConflict, CodeUnsupported, golibrpc.CodeAccessDenied, CodeFileRefused}},
			func(ctx context.Context, p docRename) (any, error) {
				w := workspaceOf(ctx)
				if err := w.Docs().Rename(ctx, p.From, p.To); err != nil {
					return nil, err
				}
				touch(w, p.From, p.To)
				return nil, nil
			}),
		module.Handle(module.Contract{Verb: "doc.remove", Effect: module.EffectWrite, Since: 1, Scope: ws, Audience: user,
			Errors: []int64{CodeNoSuchWorkspace, CodeNotFound, CodeConflict, CodeUnsupported, golibrpc.CodeAccessDenied, CodeFileRefused}},
			func(ctx context.Context, p docRemove) (any, error) {
				w := workspaceOf(ctx)
				if err := w.Docs().Remove(ctx, p.Path, vfs.Version(p.Version)); err != nil {
					return nil, err
				}
				touch(w, p.Path)
				return nil, nil
			}),
	}
}

// writeDoc is doc.write (raw: doc.write_raw) on workspace w's file at path: written at version
// through the workspace's documents, then indexed at once. file.write on a path a workspace indexes
// is this too. A create that would be a second file of a task is refused, and any other create in a
// todo store written under that store's lock (oneTaskFile).
func (s *Server) writeDoc(ctx context.Context, w Workspace, path string, content []byte, version vfs.Version, raw bool) (vfs.Version, error) {
	write := w.Docs().Write
	if raw {
		write = w.Docs().WriteRaw
	}
	var v vfs.Version
	err := s.oneTaskFile(ctx, filepath.Join(w.Root(), filepath.FromSlash(path)), content, version, func() (err error) {
		v, err = write(ctx, path, content, version)
		return err
	})
	if err != nil {
		return "", err
	}
	touch(w, path) // indexed now, not when a watch or a poll gets to it
	return v, nil
}

// TaskFiles is the daemon's guard of a client's create in a todo store
// (docs/decisions/todos.md#a-tasks-file-is-written-at-one-path): write, the create of content at
// the absolute path abs, is run under the lock the store's own moves take, unless the content would
// be a second file of a task, whose id and path in its store it answers instead ("" when written).
// write's error is its own. The daemon's own todo writes never come here: they go through the
// store's documents, not doc.write or file.write.
type TaskFiles func(ctx context.Context, abs string, content []byte, write func() error) (id, at string, err error)

// WithTaskFiles refuses a client's create of a second file of a task with f's check.
func WithTaskFiles(f TaskFiles) Option { return func(o *options) { o.taskFiles = f } }

// oneTaskFile runs write, the write of content at abs at version: a create (version "") through the
// todo stores' guard, which refuses one that would be a second file of a task (CodeConflict) and
// writes any other under its store's lock; anything else as it is.
func (s *Server) oneTaskFile(ctx context.Context, abs string, content []byte, version vfs.Version, write func() error) error {
	if version != "" || s.taskFiles == nil || !filepath.IsAbs(abs) {
		return write()
	}
	id, at, err := s.taskFiles(ctx, abs, content, write)
	if err != nil || at == "" {
		return err
	}
	return &golibrpc.Error{Code: CodeConflict, Message: fmt.Sprintf("task %s is at %s: a task's file is written at one path", id, at)}
}

// touch tells the workspace's indexer that paths changed through the API, so a file saved in a client
// is indexed at once, whatever the follower is doing — watching, polling, or still scanning. The
// indexer re-reads each path and decides for itself (eligible, unchanged, gone).
func touch(w Workspace, paths ...string) {
	if w.Index() == nil {
		return
	}
	for _, p := range paths {
		w.Index().Touch(p)
	}
}
