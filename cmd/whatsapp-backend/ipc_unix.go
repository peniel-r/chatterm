//go:build unix

package main

import (
	"net"
	"os"
)

const ipcTarget = "backend.sock"

func dialBackend() (net.Conn, error) {
	return net.Dial("unix", ipcTarget)
}

func listenBackend() (net.Listener, error) {
	os.Remove(ipcTarget) // left over from a crash
	return net.Listen("unix", ipcTarget)
}

func cleanupBackend() {}
