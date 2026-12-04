//go:build ignore

// check_sdk is the CLI entry point for the SDK isolation guard.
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
	vs, err := archcheck.SDKViolations(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "check-sdk-isolation:", err)
		os.Exit(2)
	}
	if len(vs) == 0 {
		fmt.Println("check-sdk-isolation: ok")
		return
	}
	for _, v := range vs {
		fmt.Fprintln(os.Stderr, "SDK:", v)
	}
	os.Exit(1)
}
