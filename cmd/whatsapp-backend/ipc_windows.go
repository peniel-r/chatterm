//go:build windows

package main

import (
	"net"
	"os"
	"strings"
	"time"
)

const ipcTarget = "backend.addr"

func dialBackend() (net.Conn, error) {
	data, err := os.ReadFile(ipcTarget)
	if err != nil {
		return nil, err
	}
	addr := strings.TrimSpace(string(data))
	if addr == "" {
		return nil, os.ErrNotExist
	}
	return net.DialTimeout("tcp", addr, time.Second)
}

func listenBackend() (net.Listener, error) {
	os.Remove(ipcTarget) // left over from a crash
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(ipcTarget, []byte(ln.Addr().String()+"\n"), 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func cleanupBackend() {
	os.Remove(ipcTarget)
}
