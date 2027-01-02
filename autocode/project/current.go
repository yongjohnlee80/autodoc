package project

import (
	"context"
	"fmt"
)

// Host is what a window's project asks of AutoDoc's host (feature.Core has all of it).
type Host interface {
	// ProjectMoved is told once the project is another: what was asked for the one before is stale.
	ProjectMoved()
	// ProjectSession goes to folder's session, the window starting again, or runs here to move this one.
	ProjectSession(folder string, still func() bool, here func())
	// UseWorkspace enters a workspace that is ready, and else changes nothing and answers an error.
	UseWorkspace(name string) error
	// Go runs work off the loop, and then on it with what work answers.
	Go(work func(context.Context) any, then func(any))
}

// Follower is a feature that holds a project's state: the tree, and later a language server, a debug
// session, a git view.
type Follower interface {
	// Leaving may refuse a move, with an error. It only asks or prepares and changes nothing: another
	// follower asked after it may refuse, and leaves it as it was.
	Leaving(to Project) error
	// Moved is told once the project and its KB are settled. It may not refuse.
	Moved(from, to Project)
}

// Current is the project a window shows now. All of it is the loop's.
type Current struct {
	records   *Records
	at        Project
	host      Host
	followers []Follower
	asked     uint64 // the Switches asked for: only the latest moves the window
}

// Hold is a window's project, p at its start.
func (rs *Records) Hold(p Project) *Current { return &Current{records: rs, at: p} }

// Use gives c the host it moves in, before the first Switch.
func (c *Current) Use(h Host) { c.host = h }

// Follow has f hear of each move, after those that followed before it.
func (c *Current) Follow(f Follower) { c.followers = append(c.followers, f) }

// Project is the project shown now.
func (c *Current) Project() Project { return c.at }

// Root is its folder, "" for none: tui.Product's Project, asked at each use.
func (c *Current) Root() string { return c.at.Root }

// KB is the KB chosen for it, as this window holds it: tui.Product's KB.
func (c *Current) KB() string { return c.at.KB }

// Switch makes dir the window's project while it runs: File › Open project… and the start page. It returns
// at once: the disk is read and written off the loop, and done, on the loop, hears how it ended.
//
// All that can fail comes first: the folder and its record are read, every follower is asked, and
// the record is told it is opened. An error leaves the window on the project it had, with nothing
// told to anyone but done. Then the move is one step: the project is dir's, the host is told, and the
// KB its record names is entered. One that is not ready leaves the KB in use as it is, which the host
// says; so does a record that names none. The followers are told last, the project and the KB settled.
//
// A window whose session has a project leaves it, for dir's own: it starts again there, and done is not
// called. Unsaved files are asked about first, and the user may stay.
//
// The project already shown is no move. A Switch asked for since takes this one's place, and done is
// not called: what the user chose last is where the window goes.
func (c *Current) Switch(dir string, done func(error)) {
	c.asked++
	asked := c.asked
	type found struct {
		to  Project
		err error
	}
	c.host.Go(func(context.Context) any {
		to, err := c.records.find(dir)
		return found{to, err}
	}, func(v any) {
		f := v.(found)
		switch {
		case asked != c.asked:
		case f.err != nil:
			done(f.err)
		case f.to.Root == c.at.Root:
			done(nil)
		default:
			if err := c.leaving(f.to); err != nil {
				done(err)
				return
			}
			c.host.ProjectSession(f.to.Root, func() bool { return asked == c.asked }, func() {
				c.host.Go(func(context.Context) any { return found{err: c.records.opened(f.to)} }, func(v any) {
					if asked != c.asked {
						return
					}
					err := v.(found).err
					if err == nil {
						err = c.leaving(f.to) // again: what a follower holds may be another since it was asked
					}
					if err == nil {
						c.move(f.to)
					}
					done(err)
				})
			})
		}
	})
}

// leaving asks every follower whether the window may go to another project.
func (c *Current) leaving(to Project) error {
	for _, f := range c.followers {
		if err := f.Leaving(to); err != nil {
			return fmt.Errorf("still in %s: %w", c.at.Root, err)
		}
	}
	return nil
}

// move is the move itself, in one turn of the loop. Nothing in it can fail.
func (c *Current) move(to Project) {
	from := c.at
	c.at = to
	c.host.ProjectMoved()
	if to.KB != "" {
		_ = c.host.UseWorkspace(to.KB) // not ready: the host says which KB is in use, and why
	}
	for _, f := range c.followers {
		f.Moved(from, to)
	}
}

// SetKB makes name the project's KB: tui.Product's KBChosen. It is this window's at once, and the
// record's once written; an error is a write that failed, tried again when the row is picked again.
// With no project there is nothing to choose it for.
func (c *Current) SetKB(name string) error {
	if c.at.Root == "" {
		return nil
	}
	c.at.KB = name
	return c.records.change(c.at.Root, func(r record) { r.set(fieldKB, name) })
}

// RenameKB is the KB from being called to now: tui.Product's KBRenamed. The record's becomes to only
// while it names from still: a KB another window chose for the project since then is kept.
func (c *Current) RenameKB(from, to string) error {
	if c.at.Root == "" {
		return nil
	}
	if c.at.KB == from {
		c.at.KB = to
	}
	return c.records.change(c.at.Root, func(r record) {
		if r.text(fieldKB) == from {
			r.set(fieldKB, to)
		}
	})
}
