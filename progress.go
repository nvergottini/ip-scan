package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"golang.org/x/term"
)

// isTerminal reports whether w is a terminal that understands the ANSI escape
// sequences used for color and the progress bar. On Windows this turns on
// escape-sequence processing in the console; a console where that fails
// counts as no terminal, so output stays plain. Tests replace it.
var isTerminal = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd())) && enableANSI(f)
}

// terminalWidth returns w's width in columns, or 80 if unknown. Tests
// replace it.
var terminalWidth = func(w io.Writer) int {
	if f, ok := w.(*os.File); ok {
		if width, _, err := term.GetSize(int(f.Fd())); err == nil && width > 0 {
			return width
		}
	}
	return 80
}

// progress draws a one-line bar, redrawn in place with a carriage return:
//
//	[##########··········]  37/254  alive 5
type progress struct {
	w     io.Writer
	width int // terminal columns
	total int

	mu    sync.Mutex
	done  int
	alive int
}

func newProgress(w io.Writer, total int) *progress {
	p := &progress{w: w, width: terminalWidth(w), total: total}
	p.draw()
	return p
}

// add records one finished address and redraws. It is safe for concurrent use.
func (p *progress) add(r Result) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done++
	if r.Alive {
		p.alive++
	}
	p.draw()
}

// clear erases the bar so that later output starts on a clean line.
func (p *progress) clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprint(p.w, "\r\033[K")
}

func (p *progress) draw() {
	digits := len(fmt.Sprint(p.total))
	text := fmt.Sprintf("  %*d/%d  alive %d", digits, p.done, p.total, p.alive)
	// Leave the last column free so the line never wraps.
	barWidth := min(p.width-len(text)-3, 50)
	if barWidth < 5 {
		fmt.Fprintf(p.w, "\r%s\033[K", strings.TrimLeft(text, " "))
		return
	}
	filled := barWidth * p.done / max(p.total, 1)
	fmt.Fprintf(p.w, "\r[%s%s]%s\033[K",
		strings.Repeat("#", filled), strings.Repeat("·", barWidth-filled), text)
}
