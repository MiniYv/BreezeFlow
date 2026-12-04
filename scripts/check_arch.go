//go:build ignore

// check_arch is the CLI entry point for the layering guard; rules live in internal/archcheck.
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
	vs, err := archcheck.LayeringViolations(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "check-arch:", err)
		os.Exit(2)
	}
	if len(vs) == 0 {
		fmt.Println("check-arch: ok")
		return
	}
	for _, v := range vs {
		fmt.Fprintln(os.Stderr, "ARCH:", v)
	}
	os.Exit(1)
}
