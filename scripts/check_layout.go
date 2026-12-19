//go:build ignore

// check_layout is the CLI entry point for the layout budget guard.
package main

import (
	"fmt"
	"os"

	"obrt/internal/archcheck"
)

func main() {
	dir := "."
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	vs, err := archcheck.LayoutViolations(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "check-layout:", err)
		os.Exit(2)
	}
	if len(vs) == 0 {
		fmt.Println("check-layout: ok")
		return
	}
	for _, v := range vs {
		fmt.Fprintln(os.Stderr, "LAYOUT:", v.String())
	}
	os.Exit(1)
}
