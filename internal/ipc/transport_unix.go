//go:build unix

package ipc

import (
	"net"
	"os"
)

// Endpoint is the file in the data folder (the working directory) that
// frontends use to find the backend.
const Endpoint = "backend.sock"

// Dial connects to a running backend in the current folder.
func Dial() (net.Conn, error) {
	return net.Dial("unix", Endpoint)
}

// Listen starts serving frontends, replacing a stale socket left by a crash.
func Listen() (net.Listener, error) {
	os.Remove(Endpoint)
	return net.Listen("unix", Endpoint)
}

// Cleanup removes what Listen created. Closing a unix listener already
// removes its socket file.
func Cleanup() {}
