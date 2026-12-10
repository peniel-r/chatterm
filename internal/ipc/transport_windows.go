//go:build windows

package ipc

import (
	"net"
	"os"
	"strings"
	"time"
)

// Endpoint is the file in the data folder (the working directory) that
// frontends use to find the backend: Windows has no usable unix sockets
// everywhere, so the backend listens on a loopback port and writes it here.
const Endpoint = "backend.addr"

// Dial connects to a running backend in the current folder.
func Dial() (net.Conn, error) {
	data, err := os.ReadFile(Endpoint)
	if err != nil {
		return nil, err
	}
	addr := strings.TrimSpace(string(data))
	if addr == "" {
		return nil, os.ErrNotExist
	}
	return net.DialTimeout("tcp", addr, time.Second)
}

// Listen starts serving frontends on a free loopback port and publishes it.
func Listen() (net.Listener, error) {
	os.Remove(Endpoint) // left over from a crash
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(Endpoint, []byte(ln.Addr().String()+"\n"), 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Cleanup removes the published address.
func Cleanup() {
	os.Remove(Endpoint)
}
