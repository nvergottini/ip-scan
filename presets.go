package main

import (
	"fmt"
	"net/netip"
	"os"
	"strings"
)

// preset is one entry from the -file list, offered as a suggestion in the
// web page's target field.
type preset struct {
	Target  string // as written in the file
	Comment string // optional text after the first comma
	key     string // targetKey of its addresses
}

// readPresets reads a preset file: one target per line, optionally followed
// by a comma and a comment. Blank lines and lines starting with # are
// skipped. Every target must pass the same checks as on the command line.
//
//	192.168.1.0/24, Office LAN
//	10.0.5.1-50
func readPresets(path string) ([]preset, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var presets []preset
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		target, comment, _ := strings.Cut(line, ",")
		target, comment = strings.TrimSpace(target), strings.TrimSpace(comment)
		addrs, err := parseTargets(target)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, i+1, err)
		}
		presets = append(presets, preset{Target: target, Comment: comment, key: targetKey(addrs)})
	}
	return presets, nil
}

// targetKey identifies the addresses a target covers, so that different ways
// of writing the same target ("192.168.1.0/24" and "192.168.1.1-254") share
// cached results. For a contiguous target the first and last addresses are
// enough; others (such as 10.10.*.1) list every address.
func targetKey(addrs []netip.Addr) string {
	first, last := addrs[0], addrs[len(addrs)-1]
	if toUint(last)-toUint(first) == uint32(len(addrs)-1) {
		return first.String() + "-" + last.String()
	}
	keys := make([]string, len(addrs))
	for i, a := range addrs {
		keys[i] = a.String()
	}
	return strings.Join(keys, ",")
}
