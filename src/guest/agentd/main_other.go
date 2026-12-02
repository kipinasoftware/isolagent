//go:build !linux && !windows

package main

import "log"

// agentd only runs inside the Linux guest. This stub lets the portable parts
// (session.go) build and be unit tested on the Mac.
func main() { log.Fatal("agentd only runs on Linux") }
