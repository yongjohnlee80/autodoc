// Package project is what AutoCode has open: a folder, and what is remembered of it. To open one
// declares nothing, scans nothing and indexes nothing. Its record is a file of its own in AutoCode's
// state folder, shared by every window.
package project

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	corepaths "github.com/yongjohnlee80/autodoc/core/paths"
	"github.com/yongjohnlee80/autodoc/internal/filelock"
)

// Project is a folder AutoCode has open. The zero Project is none: the start page.
type Project struct {
	Root string // absolute, its symlinks resolved: its identity
	KB   string // the AutoDoc workspace the user last chose as its KB; "" is none chosen yet
}

// Records are the projects' records, one JSON file each in a folder: {root, kb, opened}, beside
// whatever other fields a later AutoCode keeps there. A change of one is a read, a merge of the
// fields changed and a write, under the project's own lock, so two windows on one project never lose
// each other's change.
type Records struct {
	dir string
	now func() time.Time
}

// In is the records kept in the state folder stateDir.
func In(stateDir string) *Records {
	return &Records{dir: filepath.Join(stateDir, "projects"), now: time.Now}
}

// The fields of a record this package reads and writes.
const (
	fieldRoot   = "root"
	fieldKB     = "kb"
	fieldOpened = "opened"
)

// record is a record's fields as the file holds them: one this build does not know stays as it is.
type record map[string]json.RawMessage

func (r record) text(field string) string {
	var s string
	_ = json.Unmarshal(r[field], &s) // absent, or not a text: ""
	return s
}

func (r record) set(field, value string) {
	b, _ := json.Marshal(value) // a string always marshals
	r[field] = b
}

func (r record) opened() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, r.text(fieldOpened))
	return t
}

// path is root's record. The root in it is compared with root when it is read: a long path's name is
// cut and hashed (core/paths, Name).
func (rs *Records) path(root string) string {
	return filepath.Join(rs.dir, corepaths.Name(root)+".json")
}

// read is root's record, empty when there is none yet.
func (rs *Records) read(root string) (record, error) {
	b, err := os.ReadFile(rs.path(root))
	if errors.Is(err, fs.ErrNotExist) {
		return record{}, nil
	}
	if err != nil {
		return nil, err
	}
	r := record{}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("the record of %s (%s) cannot be read: %w", root, rs.path(root), err)
	}
	if got := r.text(fieldRoot); got != "" && got != root {
		return nil, fmt.Errorf("%s is the record of %s, not of %s", rs.path(root), got, root)
	}
	return r, nil
}

// change is one change of root's record: fn is handed it as it is on disk, under its lock.
func (rs *Records) change(root string, fn func(record)) (err error) {
	if err := os.MkdirAll(rs.dir, 0o700); err != nil {
		return err
	}
	unlock, err := filelock.Lock(rs.path(root) + ".lock")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	r, err := rs.read(root)
	if err != nil {
		return err
	}
	r.set(fieldRoot, root)
	fn(r)
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return replace(rs.path(root), append(b, '\n'))
}

// replace writes b to path whole or not at all: a reader never finds half a record.
func replace(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".record-*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(f.Name()))
	}
	return nil
}

// rootOf is dir as a project's Root: absolute, its symlinks resolved, and a folder.
func rootOf(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(root)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a folder", root)
	}
	return root, nil
}

// find is the project at dir as its record has it, with nothing written.
func (rs *Records) find(dir string) (Project, error) {
	root, err := rootOf(dir)
	if err != nil {
		return Project{}, err
	}
	r, err := rs.read(root)
	if err != nil {
		return Project{}, err
	}
	return Project{Root: root, KB: r.text(fieldKB)}, nil
}

// opened notes in p's record that it was opened now.
func (rs *Records) opened(p Project) error {
	return rs.change(p.Root, func(r record) { r.set(fieldOpened, rs.now().UTC().Format(time.RFC3339Nano)) })
}

// Open opens the project at dir, "" for the one last opened. It answers the zero Project, the start
// page, when none was opened yet, or when that one's folder is gone: another is not opened unasked.
func (rs *Records) Open(dir string) (Project, error) {
	if dir == "" {
		recent, err := rs.Recent()
		if err != nil || len(recent) == 0 {
			return Project{}, err
		}
		if dir = recent[0].Root; !isDir(dir) {
			return Project{}, nil
		}
	}
	p, err := rs.find(dir)
	if err != nil {
		return Project{}, err
	}
	return p, rs.opened(p)
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// Recent are the projects opened, the last first: the start page's. One whose folder is gone is
// among them, for the page to say so. A record that cannot be read is left out, and left alone.
func (rs *Records) Recent() ([]Project, error) {
	entries, err := os.ReadDir(rs.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type seen struct {
		Project
		at time.Time
	}
	var all []seen
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(rs.dir, e.Name()))
		r := record{}
		if err != nil || json.Unmarshal(b, &r) != nil || r.text(fieldRoot) == "" {
			continue
		}
		all = append(all, seen{Project{Root: r.text(fieldRoot), KB: r.text(fieldKB)}, r.opened()})
	}
	slices.SortFunc(all, func(a, b seen) int { return cmp.Or(b.at.Compare(a.at), cmp.Compare(a.Root, b.Root)) })
	out := make([]Project, len(all))
	for i, s := range all {
		out[i] = s.Project
	}
	return out, nil
}
