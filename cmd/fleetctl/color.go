package main

import (
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

// noColor is the global --no-color flag.
var noColor bool

// colorReset ends whatever colour a log left on when following stops halfway through a line.
const colorReset = "\x1b[0m"

// isTerminal reports whether w is a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// forceColor turns colour on regardless of the writer (tests).
var forceColor bool

// colorOn reports whether output to w gets colour: a terminal, and not --no-color, NO_COLOR
// or TERM=dumb.
func colorOn(w io.Writer) bool {
	if forceColor {
		return true
	}
	return isTerminal(w) && !noColor && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

// colorOut is w for job logs: the worker runs Pulumi with colour on, which a terminal
// shows as is; anywhere else (a pipe, a file, NO_COLOR, --no-color) the escape codes go.
func colorOut(w io.Writer) io.Writer {
	if colorOn(w) {
		return w
	}
	return &ansiStripper{w: w}
}

// paint colours fleetctl's own output for one writer, or leaves it plain (painter).
type paint bool

func painter(w io.Writer) paint { return paint(colorOn(w)) }

func (p paint) wrap(code, s string) string {
	if !p || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + colorReset
}

func (p paint) Bold(s string) string   { return p.wrap("1", s) }
func (p paint) Dim(s string) string    { return p.wrap("2", s) }
func (p paint) Red(s string) string    { return p.wrap("31", s) }
func (p paint) Green(s string) string  { return p.wrap("32", s) }
func (p paint) Yellow(s string) string { return p.wrap("33", s) }
func (p paint) Cyan(s string) string   { return p.wrap("36", s) }

// State colours a status-like word: good green, bad red, in progress yellow, waiting cyan.
func (p paint) State(s string) string {
	switch s {
	case "succeeded", "active", "alive", "ready", "yes", "generated":
		return p.Green(s)
	case "failed", "deleted", "lost":
		return p.Red(s)
	case "running", "no", "configured":
		return p.Yellow(s)
	case "queued":
		return p.Cyan(s)
	}
	switch verb, queued := strings.CutSuffix(s, " (queued)"); verb { // a cluster's: clusterState
	case "creating", "updating", "destroying":
		if queued {
			return p.Cyan(s)
		}
		return p.Yellow(s)
	}
	return s
}

// visibleLen is the width of s on screen: its runes without escape sequences.
func visibleLen(s string) int {
	return utf8.RuneCountInString(ansiPattern.ReplaceAllString(s, ""))
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// ansiStripper removes ANSI escape sequences (CSI such as ESC[1;32m, and two-byte ones)
// from what it writes. A log arrives in chunks, so a sequence cut off at the end of one
// write is held back and finished with the next.
type ansiStripper struct {
	w       io.Writer
	pending []byte
}

func (s *ansiStripper) Write(p []byte) (int, error) {
	in := append(s.pending, p...)
	s.pending = nil
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); {
		if in[i] != 0x1b {
			out = append(out, in[i])
			i++
			continue
		}
		end, complete := escapeEnd(in, i)
		if !complete {
			s.pending = append([]byte(nil), in[i:]...)
			break
		}
		i = end
	}
	if _, err := s.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// escapeEnd returns where the escape sequence starting at in[i] (ESC) ends, and whether it
// is complete within in.
func escapeEnd(in []byte, i int) (int, bool) {
	if i+1 >= len(in) {
		return 0, false
	}
	if in[i+1] != '[' {
		// nF/Fp/Fe: ESC, intermediate bytes (0x20-0x2F, e.g. "(" in ESC ( B), one final byte
		j := i + 1
		for j < len(in) && in[j] >= 0x20 && in[j] <= 0x2f {
			j++
		}
		if j >= len(in) {
			return 0, false
		}
		return j + 1, true
	}
	for j := i + 2; j < len(in); j++ { // CSI: parameter and intermediate bytes, then a final byte
		if in[j] >= 0x40 && in[j] <= 0x7e {
			return j + 1, true
		}
		if in[j] < 0x20 || in[j] > 0x3f {
			return j, true // not a well-formed CSI: drop what we have, keep the rest
		}
	}
	return 0, false
}
