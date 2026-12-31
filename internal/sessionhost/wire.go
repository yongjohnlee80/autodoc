package sessionhost

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Protocol is what a window and a host speak. A host lives on through updates, so a window speaks to
// every host from MinProtocol on; kindHello, kindWelcome and kindEnd never change.
const (
	Protocol    = 1
	MinProtocol = 1
)

// A frame is its kind, the terminal it is about (0 for none), and its bytes: orders and answers as
// JSON, a terminal's input and output as they are.
type frame struct {
	kind kind
	term uint32
	body []byte
}

type kind uint8

const (
	// a window's
	kindHello  kind = iota + 1 // hello
	kindOpen                   // Plan; answered with kindOpened
	kindShow                   // begin to send the terminal
	kindInput                  // bytes for the program
	kindResize                 // size
	kindClose                  // hang the program up, and forget it once it has ended
	kindLetGo                  // the answer to the host's: nothing of the session's goes on here
	kindEnd                    // end the session: every program is hung up, and the host ends
)

const (
	// the host's
	kindWelcome  kind = iota + 65 // welcome
	kindRefused                   // refusal; the connection is closed after it
	kindOpened                    // opened
	kindScreen                    // size, then the bytes that draw it
	kindOutput                    // what the program wrote
	kindSized                     // size: the screen changed here
	kindEnded                     // ended: the program is over, after all it wrote
	kindTakeover                  // another window takes the session: let go
)

// maxFrame bounds a frame's bytes: a screen with a full scrollback on a wide terminal is a few MB.
const maxFrame = 64 << 20

const headerSize = 1 + 4 + 4

// append writes f after b, as it goes over the connection.
func (f frame) append(b []byte) []byte {
	b = append(b, byte(f.kind))
	b = binary.BigEndian.AppendUint32(b, f.term)
	b = binary.BigEndian.AppendUint32(b, uint32(len(f.body)))
	return append(b, f.body...)
}

// readFrame reads one frame. Its bytes are the caller's own.
func readFrame(r io.Reader) (frame, error) {
	var h [headerSize]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return frame{}, err
	}
	n := binary.BigEndian.Uint32(h[5:])
	if n > maxFrame {
		return frame{}, fmt.Errorf("sessionhost: a frame of %d bytes", n)
	}
	f := frame{kind: kind(h[0]), term: binary.BigEndian.Uint32(h[1:])}
	if n > 0 {
		f.body = make([]byte, n)
		if _, err := io.ReadFull(r, f.body); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return frame{}, err
		}
	}
	return f, nil
}

// told is a frame whose bytes are v as JSON.
func told(k kind, term uint32, v any) frame {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // every v is a struct of this file's
	}
	return frame{kind: k, term: term, body: b}
}

func (f frame) read(v any) error {
	if err := json.Unmarshal(f.body, v); err != nil {
		return fmt.Errorf("sessionhost: a frame of kind %d: %w", f.kind, err)
	}
	return nil
}

// hello is a window's first frame.
type hello struct {
	Protocol int    `json:"protocol"`
	Product  string `json:"product"`
	// Takeover is that the user agreed to take the session from the window that has it.
	Takeover bool `json:"takeover,omitempty"`
}

// welcome is the host's answer: the window is attached.
type welcome struct {
	Protocol  int        `json:"protocol"`
	Session   string     `json:"session"`
	Terminals []Terminal `json:"terminals"`
	// Unanswered is that the window it was taken from did not say that it let go: what it had begun
	// may still be done there.
	Unanswered bool `json:"unanswered,omitempty"`
}

// Terminal is one of a session's terminals.
type Terminal struct {
	ID    uint32 `json:"id"`
	Label string `json:"label"`
	Ended bool   `json:"ended,omitempty"`
	Code  int    `json:"code,omitempty"`
}

// The codes of a refusal.
const (
	refusedBusy     = "busy"     // another window has the session
	refusedProduct  = "product"  // the session is another product's
	refusedProtocol = "protocol" // the host does not speak the window's
	refusedEnding   = "ending"   // the session is being ended
)

type refusal struct {
	Code string `json:"code"`
	Min  int    `json:"min,omitempty"` // refusedProtocol: what the host speaks
	Max  int    `json:"max,omitempty"`
}

// Plan is a program to start, as the window worked it out. Env is all of its environment.
type Plan struct {
	Label string   `json:"label"`
	Path  string   `json:"-"` // planBytes
	Args  []string `json:"-"` // planBytes
	Env   []string `json:"-"` // planBytes
	Dir   string   `json:"-"` // planBytes
	Rows  int      `json:"rows"`
	Cols  int      `json:"cols"`
}

// planBytes is a Plan as it goes over the connection: a path, an argument or a variable is any bytes,
// and JSON's text would change those that are no UTF-8.
type planBytes struct {
	Path []byte   `json:"path"`
	Args [][]byte `json:"args,omitempty"`
	Env  [][]byte `json:"env"`
	Dir  []byte   `json:"dir"`
}

type planRest Plan // without its methods

type planWire struct {
	planRest
	planBytes
}

func bytesOf(all []string) [][]byte {
	out := make([][]byte, len(all))
	for i, s := range all {
		out[i] = []byte(s)
	}
	return out
}

func stringsOf(all [][]byte) []string {
	out := make([]string, len(all))
	for i, b := range all {
		out[i] = string(b)
	}
	return out
}

func (p Plan) MarshalJSON() ([]byte, error) {
	w := planWire{planRest(p), planBytes{Path: []byte(p.Path), Args: bytesOf(p.Args), Env: bytesOf(p.Env), Dir: []byte(p.Dir)}}
	return json.Marshal(w)
}

func (p *Plan) UnmarshalJSON(b []byte) error {
	var w planWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*p = Plan(w.planRest)
	p.Path, p.Args, p.Env, p.Dir = string(w.planBytes.Path), stringsOf(w.planBytes.Args), stringsOf(w.planBytes.Env), string(w.planBytes.Dir)
	return nil
}

// opening is a Plan with the number its answer carries.
type opening struct {
	No   uint32 `json:"no"`
	Plan Plan   `json:"plan"`
}

type opened struct {
	No  uint32 `json:"no"`
	Err string `json:"err,omitempty"`
}

type size struct {
	Rows int `json:"rows"`
	Cols int `json:"cols"`
}

type ended struct {
	Code int `json:"code"`
}

// screenFrame is a whole screen: its size in 8 bytes, then what draws it.
func screenFrame(term uint32, rows, cols int, draw []byte) frame {
	b := make([]byte, 0, 8+len(draw))
	b = binary.BigEndian.AppendUint32(b, uint32(rows))
	b = binary.BigEndian.AppendUint32(b, uint32(cols))
	return frame{kind: kindScreen, term: term, body: append(b, draw...)}
}

func (f frame) screen() (rows, cols int, draw []byte, err error) {
	if len(f.body) < 8 {
		return 0, 0, nil, errors.New("sessionhost: a screen without its size")
	}
	return int(binary.BigEndian.Uint32(f.body)), int(binary.BigEndian.Uint32(f.body[4:])), f.body[8:], nil
}
