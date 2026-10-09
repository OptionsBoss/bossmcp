//go:build !linux && !darwin

package mcp

import "net"

// peerUID has no implementation on this platform yet (Windows comes with
// its own port); the socket directory's permissions still apply.
func peerUID(net.Conn) (uint32, bool) { return 0, false }
