package tui

import (
	"fmt"
	"os"

	"golang.org/x/term"
)

// recordingAgentMain is the test binary as recordingAgent's agent: its terminal raw, it asks for
// bracketed paste when "bracketed" is beside it, says ready, then writes every byte it is sent to
// report beside itself, the file open only while it is written.
func recordingAgentMain() int {
	if _, err := term.MakeRaw(int(os.Stdin.Fd())); err != nil {
		fmt.Fprintln(os.Stderr, "recording agent: raw input:", err)
		return 1
	}
	if _, err := os.Stat(besideMe("bracketed")); err == nil {
		fmt.Print("\x1b[?2004h")
	}
	fmt.Print("ready\r\n")
	if err := os.WriteFile(besideMe("report"), nil, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "recording agent:", err)
		return 1
	}
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if n > 0 {
			f, ferr := os.OpenFile(besideMe("report"), os.O_WRONLY|os.O_APPEND, 0o600)
			if ferr != nil {
				fmt.Fprintln(os.Stderr, "recording agent:", ferr)
				return 1
			}
			_, _ = f.Write(buf[:n])
			f.Close()
		}
		if err != nil { // its input closed: the agent's end
			return 0
		}
	}
}
