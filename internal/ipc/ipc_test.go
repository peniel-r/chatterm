package ipc

import (
	"bufio"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/StarGames2025/Logger"

	"github.com/peniel-r/chatterm/internal/client"
	"github.com/peniel-r/chatterm/internal/provider"
	"github.com/peniel-r/chatterm/internal/state"
	apptypes "github.com/peniel-r/chatterm/internal/types"
)

func TestServe(t *testing.T) {
	logger, err := Logger.NewLogger(Logger.ERROR, filepath.Join(t.TempDir(), "test.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(logger.Close)
	s := state.New(nil, logger)
	chat := provider.Key(provider.WhatsApp, "491701234567@s.whatsapp.net")
	ref := apptypes.ChatRef{ID: chat, Handle: "491701234567"}
	t0 := time.Date(2026, 5, 6, 9, 0, 0, 0, time.Local)
	s.UpdateChat(state.ChatUpdate{Ref: ref, Name: "Alice", LastTime: t0, Unread: 2})
	s.AddMessage(chat, apptypes.Message{ID: "m1", Sender: "Alice", Content: "hi", Timestamp: t0,
		Reactions: map[string]string{"a": "👍", "b": "👍", "c": "❤️"}})

	reg := provider.NewRegistry()
	reg.Register(client.New(s, nil))
	srv := NewServer(s, reg)
	go srv.Run()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go srv.Serve(inR, outW)
	events := bufio.NewScanner(outR)
	next := func(want string) Event {
		t.Helper()
		for events.Scan() {
			var e Event
			if err := json.Unmarshal(events.Bytes(), &e); err != nil {
				t.Fatal(err)
			}
			if e.Type == want {
				return e
			}
		}
		t.Fatalf("no %s event", want)
		return Event{}
	}
	send := func(r Request) {
		b, _ := json.Marshal(r)
		inW.Write(append(b, '\n'))
	}

	send(Request{Cmd: "chats"})
	e := next("chats")
	if len(e.Chats) != 1 || e.Chats[0].Name != "Alice" || e.Chats[0].Unread != 2 || e.Chats[0].ID != chat || e.Chats[0].Provider != provider.WhatsApp {
		t.Fatalf("chats = %+v", e.Chats)
	}

	send(Request{Cmd: "messages", Chat: chat})
	e = next("messages")
	if len(e.Messages) != 1 || e.Messages[0].Content != "hi" || e.Messages[0].Time != "09:00" || e.Messages[0].Reactions != "👍 2  ❤️" {
		t.Fatalf("messages = %+v", e.Messages)
	}

	send(Request{Cmd: "mark_read", Chat: chat})
	send(Request{Cmd: "chats"})
	if e = next("chats"); e.Chats[0].Unread != 0 {
		t.Fatalf("unread after mark_read = %d", e.Chats[0].Unread)
	}

	send(Request{Cmd: "react", Chat: chat, Msg: "missing"})
	next("error")

	// State changes reach every connected frontend.
	in2R, in2W := io.Pipe()
	out2R, out2W := io.Pipe()
	go srv.Serve(in2R, out2W)
	srv.WaitClient()
	in2W.Write([]byte(`{"cmd":"chats"}` + "\n"))
	second := bufio.NewScanner(out2R)
	second.Scan() // the chats answer: the second frontend is registered
	// Read concurrently: pipes are unbuffered and broadcast writes to the frontends one by one.
	got := make(chan string, 1)
	go func() { second.Scan(); got <- second.Text() }()
	s.SetQR("wa", "QR")
	next("update")
	if text := <-got; !strings.Contains(text, `"update"`) {
		t.Fatalf("second frontend got %q, want an update", text)
	}
	send(Request{Cmd: "chats"})
	if e = next("chats"); len(e.Providers) != 1 || e.Providers[0].QR != "QR" || e.Providers[0].PairingHelp == "" {
		t.Fatalf("providers = %+v, want the QR of the WhatsApp provider", e.Providers)
	}

	send(Request{Cmd: "shutdown"})
	select {
	case <-srv.Shutdown():
	case <-time.After(time.Second):
		t.Fatal("no shutdown")
	}
	inW.Close()
	in2W.Close()
}

// fakeService is a second chat service that can only send plain text.
type fakeService struct {
	provider.Provider // other methods are not used and would panic
	sent              chan string
}

func (f *fakeService) ID() string          { return "fake" }
func (f *fakeService) Name() string        { return "Fake" }
func (f *fakeService) Tag() string         { return "F" }
func (f *fakeService) PairingHelp() string { return "" }
func (f *fakeService) Capabilities() provider.Capabilities {
	return provider.Capabilities{}
}
func (f *fakeService) DisplayName(c apptypes.ChatItem) string { return "fake:" + c.Name }
func (f *fakeService) SenderName(apptypes.Message) string     { return "" }
func (f *fakeService) SendMessage(chat, text string, _ *apptypes.Message) error {
	f.sent <- chat + "|" + text
	return nil
}

// Requests go to the provider that owns the chat's prefix, and features the
// provider lacks are refused before it is called.
func TestRoutingAndCapabilities(t *testing.T) {
	logger, err := Logger.NewLogger(Logger.ERROR, filepath.Join(t.TempDir(), "test.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(logger.Close)
	s := state.New(nil, logger)
	svc := &fakeService{sent: make(chan string, 1)}
	reg := provider.NewRegistry()
	reg.Register(client.New(s, nil))
	reg.Register(svc)
	s.UpdateChat(state.ChatUpdate{Ref: apptypes.ChatRef{ID: "fake:room:1", Handle: "room"}, Name: "Room", LastTime: time.Now()})
	s.UpdateChat(state.ChatUpdate{Ref: apptypes.ChatRef{ID: "gone:x", Handle: "x"}, Name: "Orphan", LastTime: time.Now()})

	var got []Event
	emit := func(e Event) { got = append(got, e) }
	last := func() Event { return got[len(got)-1] }

	handle(s, reg, Request{Cmd: "chats"}, emit)
	e := last()
	if len(e.Chats) != 1 || e.Chats[0].Name != "fake:Room" || e.Chats[0].Provider != "fake" {
		t.Fatalf("chats must be named by their provider, and chats of unknown services left out: %+v", e.Chats)
	}
	if len(e.Providers) != 2 || e.Providers[0].ID != "wa" || !e.Providers[0].Capabilities.Edit || e.Providers[1].Capabilities.Edit {
		t.Fatalf("providers = %+v", e.Providers)
	}

	handle(s, reg, Request{Cmd: "send", Chat: "fake:room:1", Text: "hi"}, emit)
	select {
	case v := <-svc.sent:
		if v != "room:1|hi" {
			t.Fatalf("provider got %q, want the native chat ID without prefix", v)
		}
	case <-time.After(time.Second):
		t.Fatal("send did not reach the provider")
	}

	for _, req := range []Request{
		{Cmd: "react", Chat: "fake:room:1", Msg: "m", Emoji: "👍"},
		{Cmd: "edit", Chat: "fake:room:1", Msg: "m", Text: "x"},
		{Cmd: "send_file", Chat: "fake:room:1", Path: "f"},
		{Cmd: "send", Chat: "fake:room:1", Text: "x", ReplyTo: "m"},
		{Cmd: "send", Chat: "gone:x", Text: "x"},
		{Cmd: "send", Chat: "no-prefix", Text: "x"},
	} {
		handle(s, reg, req, emit)
		if e := last(); e.Type != "error" {
			t.Errorf("%s %s: got %+v, want an error", req.Cmd, req.Chat, e)
		}
	}
	named := false
	for _, e := range got {
		named = named || e.Type == "error" && strings.Contains(e.Text, "Fake does not support")
	}
	if !named {
		t.Errorf("a refusal should name the provider: %+v", got)
	}
}
