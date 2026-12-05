package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const (
	ansiReset = "\033[0m"
	ansiBold  = "\033[1m"
	ansiGray  = "\033[38;5;245m" // fixed mid-gray; SGR 2 (dim) is ignored by some terminals
	ansiRed   = "\033[31m"
	ansiGreen = "\033[32m"
)

// useColor reports whether to style output written to w: only for a
// terminal, and not when NO_COLOR is set (https://no-color.org) or TERM is
// "dumb".
func useColor(w io.Writer) bool {
	return isTerminal(w) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

// paint wraps s in an ANSI style when color is on.
func paint(color bool, style, s string) string {
	if !color || style == "" || s == "" {
		return s
	}
	return style + s + ansiReset
}

// writeTable writes the report; the FQDN column is left out when reverse DNS
// was disabled. With color, each row starts with a green (alive) or red
// (dead) dot, which is the only colored part; the header is bold and dead
// rows, status included, are gray.
func writeTable(w io.Writer, results []Result, showFQDN, color bool) {
	header := []string{"STATUS", "IP ADDRESS"}
	if showFQDN {
		header = append(header, "FQDN")
	}
	rows := make([][]string, len(results))
	for i, r := range results {
		status := "dead"
		if r.Alive {
			status = "alive"
		}
		rows[i] = []string{status, r.Addr.String()}
		if showFQDN {
			rows[i] = append(rows[i], r.FQDN)
		}
	}

	// Columns are padded here rather than with text/tabwriter, which would
	// count the escape sequences toward the column widths.
	widths := make([]int, len(header))
	for _, row := range append([][]string{header}, rows...) {
		for i, cell := range row {
			widths[i] = max(widths[i], len(cell))
		}
	}
	line := func(prefix string, cells []string, style func(col int) string) {
		var b strings.Builder
		b.WriteString(prefix)
		for i, cell := range cells {
			b.WriteString(paint(color, style(i), cell))
			if i < len(cells)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-len(cell)+2))
			}
		}
		fmt.Fprintln(w, b.String())
	}

	prefix := ""
	if color {
		prefix = "  " // lines up with "● "
	}
	line(prefix, header, func(int) string { return ansiBold })
	for i, r := range results {
		// Only the dot is colored; a dead row's text is gray throughout.
		dot, text := ansiRed, ansiGray
		if r.Alive {
			dot, text = ansiGreen, ""
		}
		if color {
			prefix = paint(true, dot, "●") + " "
		}
		line(prefix, rows[i], func(int) string { return text })
	}
}

// writeSummary writes the closing line, coloring the counts when color is on.
func writeSummary(w io.Writer, results []Result, elapsed time.Duration, color bool) {
	alive := 0
	for _, r := range results {
		if r.Alive {
			alive++
		}
	}
	fmt.Fprintf(w, "\n%d addresses scanned in %s: %s, %s\n",
		len(results), elapsed.Round(100*time.Millisecond),
		paint(color, ansiGreen, fmt.Sprintf("%d alive", alive)),
		paint(color, ansiRed, fmt.Sprintf("%d dead", len(results)-alive)))
}
