//go:build !cgo

package main

// main_stub.go — a no-op main for the non-cgo build so `go build`/`go vet`/
// `go test` work without a C toolchain. The cgo build's real main (boot_cgo.go)
// blocks forever; this one is never linked into the c-archive.
func main() {}
