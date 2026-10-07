//go:build darwin

package mcp

import (
	"net"

	sysunix "golang.org/x/sys/unix"
)

// peerUID is the user id of the process at the other end of a Unix socket
// connection, from the kernel (LOCAL_PEERCRED, the BSD counterpart of
// Linux's SO_PEERCRED) -- not something the peer can claim. ok is false
// when it can't be determined.
func peerUID(c net.Conn) (uid uint32, ok bool) {
	uc, isUnix := c.(*net.UnixConn)
	if !isUnix {
		return 0, false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var cred *sysunix.Xucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = sysunix.GetsockoptXucred(int(fd), sysunix.SOL_LOCAL, sysunix.LOCAL_PEERCRED)
	}); err != nil || credErr != nil {
		return 0, false
	}
	return cred.Uid, true
}
