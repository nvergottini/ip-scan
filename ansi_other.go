//go:build !windows

package main

import "os"

// enableANSI reports whether the terminal behind f handles ANSI escape
// sequences. Outside Windows, terminals do.
func enableANSI(*os.File) bool { return true }
