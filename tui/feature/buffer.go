package feature

import "github.com/yongjohnlee80/autodoc/core/kind"

// BUFFERS, AS A FEATURE HEARS THEM (tui/bufferwatch.go tells). DocWatcher is about the page shown; a
// feature that keeps something for every open file, a language server's documents say, needs the
// whole life of each buffer, shown or not.

// Buffer names an open buffer. N is its identity for its whole life; the rest is the file it is of
// now.
type Buffer struct {
	N    int       // its number, as :b shows it: never reused in a run
	Ref  FileRef   // its file in a workspace; zero for a file in none, and for a draft
	Abs  string    // its file's absolute path; "" for a draft, and until its workspace is listed
	Kind kind.Kind // how its text is read (Page.Kind)
}

// BufferWatcher hears every open buffer on the loop. For each: Opened once; then Renamed, Changed
// and Saved in any order; then Closed once, and nothing after it. None is told as the program ends:
// a watcher that holds something for a buffer lets it go in Stopped.
//
// text is the editor's text, with LF line breaks whatever the file's are. It is a snapshot, never
// changed.
//
// version is the editor's count of the buffer's changes (editor.Buffer.Changes): one more at every
// edit, undo, redo and SetValue, and never less. A Changed's is greater than any told before it for
// that buffer. It is not a Page's Version, nor the editor's Revision, which an undo takes back.
type BufferWatcher interface {
	// BufferOpened is the first the watchers hear of a buffer, as it is then. A new buffer is an
	// empty draft: a file read into it is a Renamed.
	BufferOpened(b Buffer, text []byte, version uint64)
	// BufferRenamed is its file or its kind being another. text is its text then, the same or not: a
	// file read into a draft, a draft written under a path, a file moved, a file's buffer left a
	// draft. A path that becomes known (Abs) is none.
	BufferRenamed(b, was Buffer, text []byte, version uint64)
	// BufferChanged is its text being another and its file not, once typing has paused.
	BufferChanged(b Buffer, text []byte, version uint64)
	// BufferSaved is a write of it that landed. text is what was written, which the buffer may have
	// left behind. A change still waiting is told first.
	BufferSaved(b Buffer, text []byte)
	BufferClosed(b Buffer)
}

// BufferWatchers are the features that hear buffers, in their order.
func (r *Registry) BufferWatchers() []BufferWatcher {
	if r == nil {
		return nil
	}
	var out []BufferWatcher
	for _, f := range r.Features {
		if w, ok := f.(BufferWatcher); ok {
			out = append(out, w)
		}
	}
	return out
}
