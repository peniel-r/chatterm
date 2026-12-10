package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/peniel-r/chatterm/internal/ipc"
)

// backendMsg is one event from the backend.
type backendMsg ipc.Event

// backendGoneMsg means the connection ended (logged out, stopped, restarted).
type backendGoneMsg struct{}

// reconnectedMsg is the result of connecting again.
type reconnectedMsg struct {
	conn net.Conn
	err  error
}

// pump forwards the backend's JSON lines to the program until the connection
// ends. It is the only reader of conn.
func pump(p *tea.Program, conn net.Conn) {
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var e ipc.Event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			p.Send(backendMsg(e))
		}
	}
	p.Send(backendGoneMsg{})
}

func reconnect(debug bool) tea.Cmd {
	return func() tea.Msg {
		c, err := connect(debug)
		return reconnectedMsg{c, err}
	}
}

// connect connects to the backend, starting it first if it is not running.
func connect(debug bool) (net.Conn, error) {
	if c, err := ipc.Dial(); err == nil {
		return c, nil
	}
	path := backendPath()
	cmd := exec.Command(path)
	if debug {
		cmd.Args = append(cmd.Args, "--debug")
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("could not start %s: %w", path, err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	for range 100 {
		time.Sleep(100 * time.Millisecond)
		if c, err := ipc.Dial(); err == nil {
			return c, nil
		}
		select {
		case err := <-exited:
			return nil, fmt.Errorf("chatterm-backend exited (%v), see ./.log", err)
		default:
		}
	}
	return nil, errors.New("chatterm-backend did not start listening, see ./.log")
}

// stop asks a running backend to stop and waits until it has.
func stop() error {
	c, err := ipc.Dial()
	if err != nil {
		return errors.New("chatterm-backend is not running here")
	}
	defer c.Close()
	if _, err := c.Write([]byte("{\"cmd\":\"shutdown\"}\n")); err != nil {
		return err
	}
	for range 100 {
		time.Sleep(100 * time.Millisecond)
		if c, err := ipc.Dial(); err != nil {
			return nil
		} else {
			c.Close()
		}
	}
	return errors.New("chatterm-backend did not stop")
}

// backendPath is $CHATTERM_BACKEND, else chatterm-backend next to this
// program, else on PATH.
func backendPath() string {
	if p := os.Getenv("CHATTERM_BACKEND"); p != "" {
		return p
	}
	name := "chatterm-backend"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return name
}
