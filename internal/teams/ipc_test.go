package teams

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/peniel-r/chatterm/internal/ipc"
	"github.com/peniel-r/chatterm/internal/provider"
)

type nopLog struct{}

func (nopLog) Info(...string)    {}
func (nopLog) Warning(...string) {}
func (nopLog) Error(...string)   {}

// The provider behind the real IPC server and supervisor, driven the way a
// frontend does: sign-in code, chat list, messages, then every action, and the
// refusal of what Teams can not do.
func TestThroughTheIPCServer(t *testing.T) {
	f := newFake(t)
	seed(f)
	f.pendingPolls = 1 << 30 // until the test has seen the code
	s := newState(t)
	tm := New(s, f.config(t))
	reg := provider.NewRegistry()
	reg.Register(tm)
	srv := ipc.NewServer(s, reg)
	go srv.Run()
	stop := make(chan struct{})
	defer close(stop)
	go reg.Run(context.Background(), srv, stop, nopLog{}, nil)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go srv.Serve(inR, outW)
	events := make(chan ipc.Event, 64)
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() {
			var e ipc.Event
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				events <- e
			}
		}
	}()
	ask := func(r ipc.Request) {
		b, _ := json.Marshal(r)
		inW.Write(append(b, '\n'))
	}
	// next returns the first event of a type that satisfies ok.
	next := func(typ string, ok func(ipc.Event) bool) ipc.Event {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case e := <-events:
				if e.Type == typ && ok(e) {
					return e
				}
			case <-timeout:
				t.Fatalf("no %s event that matches", typ)
			}
		}
	}
	chats := func(ok func(ipc.Event) bool) ipc.Event {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ask(ipc.Request{Cmd: "chats"})
			timeout := time.After(300 * time.Millisecond)
		wait:
			for {
				select {
				case e := <-events:
					if e.Type == "chats" && ok(e) {
						return e
					}
				case <-timeout:
					break wait
				}
			}
		}
		t.Fatal("no chats event that matches")
		return ipc.Event{}
	}

	// 1. The frontend is shown the sign-in code, and what Teams can do.
	e := chats(func(e ipc.Event) bool { return len(e.Providers) == 1 && e.Providers[0].QR != "" })
	p := e.Providers[0]
	if p.ID != "teams" || p.Name != "Teams" || !strings.Contains(p.QR, "ABCD-1234") || p.PairingHelp == "" {
		t.Fatalf("provider = %+v", p)
	}
	if c := p.Capabilities; !c.Reply || !c.React || !c.Edit || !c.ReadReceipts || c.Files || c.Pin {
		t.Fatalf("capabilities = %+v", c)
	}

	// 2. The code is entered: the chats are there, named by the provider.
	f.update(func() { f.pendingPolls = 0 })
	e = chats(func(e ipc.Event) bool { return len(e.Chats) == 2 && e.Providers[0].Connected })
	if e.Chats[0].Name != "Dana Lee" || e.Chats[0].ID != key1 || e.Chats[0].Provider != "teams" || e.Chats[0].Unread != 2 {
		t.Fatalf("chats = %+v", e.Chats)
	}

	// 3. The messages, reply quote included.
	var msgs ipc.Event
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ask(ipc.Request{Cmd: "messages", Chat: key1})
		msgs = next("messages", func(ipc.Event) bool { return true })
		if len(msgs.Messages) == 5 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(msgs.Messages) != 5 || msgs.Messages[3].Quote != "Dana Lee: lunch?" || !msgs.Messages[4].Deleted {
		t.Fatalf("messages = %+v", msgs.Messages)
	}

	// 4. Actions reach Graph.
	ask(ipc.Request{Cmd: "send", Chat: key1, Text: "ok", ReplyTo: "m4"})
	next("status", func(e ipc.Event) bool { return e.Text == "Sent ✓" })
	ask(ipc.Request{Cmd: "react", Chat: key1, Msg: "m4", Emoji: "🎉"})
	next("status", func(e ipc.Event) bool { return e.Text == "Reacted ✓" })
	ask(ipc.Request{Cmd: "edit", Chat: key1, Msg: "m2", Text: "hi again"})
	next("status", func(e ipc.Event) bool { return e.Text == "Edited ✓" })
	var paths []string
	for _, c := range f.callLog() {
		paths = append(paths, c.Method+" "+c.Path)
	}
	want := []string{
		"POST /chats/" + chat1 + "/messages/replyWithQuote",
		"POST /chats/" + chat1 + "/messages/m4/setReaction",
		"PATCH /chats/" + chat1 + "/messages/m2",
	}
	if strings.Join(paths, "\n") != strings.Join(want, "\n") {
		t.Fatalf("Graph calls:\n%s\nwant:\n%s", strings.Join(paths, "\n"), strings.Join(want, "\n"))
	}

	// 5. What Teams can not do is refused before anything is sent.
	ask(ipc.Request{Cmd: "send_file", Chat: key1, Path: "x.png"})
	next("error", func(e ipc.Event) bool { return e.Text == "Error: Teams does not support sending files" })
	if len(f.callLog()) != len(want) {
		t.Fatal("a refused file reached Graph")
	}
}
