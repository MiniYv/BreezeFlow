//go:build !windows

// qqinject is a Windows-only developer tool; elsewhere it reports that and stops.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "qqinject: windows only")
	os.Exit(1)
}
