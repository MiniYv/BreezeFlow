// Package abi provides zero-hardcoding static PE64/ELF64 RTTI and instruction
// cross-reference symbol discovery alongside the QQNT MSF compatibility matrix
// schema validator and resolver.
//
// All operations in this package are strictly read-only and depend solely on
// the Go standard library (debug/pe, debug/elf, crypto/sha256, embed, etc.).
package abi
