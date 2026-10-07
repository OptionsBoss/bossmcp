//go:build !linux

package mcp

import "net"

// peerUID has no implementation outside Linux yet (v0.1 is Linux-only,
// PROMPT.md §0); the socket directory's permissions still apply.
func peerUID(net.Conn) (uint32, bool) { return 0, false }
