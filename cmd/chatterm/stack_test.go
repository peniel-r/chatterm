package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/StarGames2025/Logger"
	"github.com/charmbracelet/x/ansi"

	"github.com/peniel-r/chatterm/internal/ipc"
	"github.com/peniel-r/chatterm/internal/provider"
	"github.com/peniel-r/chatterm/internal/state"
	apptypes "github.com/peniel-r/chatterm/internal/types"
)

// chatService is a chat service that pairs with a QR code, can send plain
// text and replies, and nothing else.
type chatService struct {
	provider.Provider // the methods below are all the stack uses
	s                 *state.AppState
	linked            chan struct{} // closed by the test: the user scanned the code
	loggedOut         chan struct{}

	mu   sync.Mutex
	sent []string // "<native chat>|<text>|<reply to>"
}

func (c *chatService) ID() string          { return "chat" }
func (c *chatService) Name() string        { return "ChatService" }
func (c *chatService) Tag() string         { return "C" }
func (c *chatService) PairingHelp() string { return "Scan this with the ChatService app:" }
func (c *chatService) Capabilities() provider.Capabilities {
	return provider.Capabilities{Reply: true}
}
func (c *chatService) DisplayName(ch apptypes.ChatItem) string { return ch.Name }
func (c *chatService) SenderName(apptypes.Message) string      { return "" }
func (c *chatService) LoggedOut() <-chan struct{}              { return c.loggedOut }
func (c *chatService) Stop()                                   {}

func (c *chatService) Start(ctx context.Context, host provider.Host) error {
	host.WaitClient() // the QR code needs a frontend to show it
	c.s.SetQR("chat", "▄▄▄▄▄\n█QRQR█\n▀▀▀▀▀")
	select {
	case <-c.linked:
	case <-ctx.Done():
		return ctx.Err()
	}
	c.s.SetQR("chat", "")
	c.s.SetConnected("chat", true)
	ref := apptypes.ChatRef{ID: provider.Key("chat", "room:1"), Handle: "room"}
	c.s.UpdateChat(state.ChatUpdate{Ref: ref, Name: "Team room", LastMsg: "welcome", LastTime: time.Now(), Unread: 1})
	c.s.AddMessage(ref.ID, apptypes.Message{ID: "m1", Sender: "Dana", Content: "welcome aboard", Timestamp: time.Now()})
	c.s.Notify()
	return nil
}

func (c *chatService) SendMessage(chat, text string, replyTo *apptypes.Message) error {
	reply := ""
	if replyTo != nil {
		reply = replyTo.ID
	}
	c.mu.Lock()
	c.sent = append(c.sent, chat+"|"+text+"|"+reply)
	c.mu.Unlock()
	key := provider.Key("chat", chat)
	c.s.AddMessage(key, apptypes.Message{ID: "out" + text, Sender: "You", FromMe: true, Content: text, Timestamp: time.Now()})
	c.s.Notify()
	return nil
}

func (c *chatService) sentLines() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sent...)
}

type nopLog struct{}

func (nopLog) Info(...string)    {}
func (nopLog) Warning(...string) {}
func (nopLog) Error(...string)   {}

// The whole stack except the network: the real TUI model talks over a socket
// to the real IPC server, which routes to a provider started by the real
// supervisor. Pairing, chats, sending, refused features and logout.
func TestStackWithASecondService(t *testing.T) {
	dir, err := os.MkdirTemp("", "stack-test") // the logger keeps its file open
	if err != nil {
		t.Fatal(err)
	}
	logger, err := Logger.NewLogger(Logger.ERROR, filepath.Join(dir, "test.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	s := state.New(nil, logger)
	svc := &chatService{s: s, linked: make(chan struct{}), loggedOut: make(chan struct{})}
	reg := provider.NewRegistry()
	reg.Register(svc)
	srv := ipc.NewServer(s, reg)
	go srv.Run()

	stop := make(chan struct{})
	ended := make(chan provider.Outcome, 1)
	go func() {
		o, _ := reg.Run(context.Background(), srv, stop, nopLog{}, nil)
		ended <- o
	}()
	defer close(stop)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); srv.Serve(conn, conn) }()
		}
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	m := newModel(&link{}, conn)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Init()
	events := bufio.NewScanner(conn)
	events.Buffer(make([]byte, 64<<10), 16<<20)
	screen := func() string { return ansi.Strip(m.View().Content) }
	// pull feeds backend events to the model until cond holds.
	pull := func(what string, cond func() bool) {
		t.Helper()
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		for !cond() {
			if !events.Scan() {
				t.Fatalf("no event while waiting for %s; screen:\n%s", what, screen())
			}
			var e ipc.Event
			if err := json.Unmarshal(events.Bytes(), &e); err != nil {
				t.Fatal(err)
			}
			m.Update(backendMsg(e))
		}
	}
	has := func(want ...string) func() bool {
		return func() bool {
			sc := screen()
			for _, w := range want {
				if !strings.Contains(sc, w) {
					return false
				}
			}
			return true
		}
	}

	// 1. Not linked: the provider's own pairing text and QR code.
	pull("the QR screen", has("Link this device to ChatService", "Scan this with the ChatService app:", "█QRQR█"))

	// 2. Linked: the chat list shows its chats, the header names the service.
	close(svc.linked)
	pull("the chat list", has("Team room", "ChatService", "● online"))

	// 3. Open the chat and reply to the message in it.
	press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	pull("the messages", has("welcome aboard"))
	m.focus = focusMessages
	press(m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	press(m, tea.KeyPressMsg{Code: 'r', Text: "r"})
	typeText(m, "thanks")
	press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	pull("the sent message", has("thanks"))
	if got := svc.sentLines(); len(got) != 1 || got[0] != "room:1|thanks|m1" {
		t.Fatalf("provider received %q, want the native chat ID and the reply target", got)
	}

	// 4. Features the service lacks are refused by the TUI, naming the service,
	// without anything reaching the provider.
	press(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // back to the chat list
	press(m, tea.KeyPressMsg{Code: tea.KeyEnter})  // into the messages
	m.focus = focusMessages
	press(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	if !has("ChatService does not support editing messages")() {
		t.Fatalf("no refusal on screen:\n%s", screen())
	}
	m.focus = focusInput
	m.input = []rune("/file x.png")
	m.submit()
	if !has("ChatService does not support sending files")() {
		t.Fatalf("no refusal for /file on screen:\n%s", screen())
	}
	// The server refuses too, should a frontend not check.
	m.request(ipc.Request{Cmd: "react", Chat: "chat:room:1", Msg: "m1", Emoji: "👍"})
	pull("the server's refusal", has("ChatService does not support reactions"))
	if got := svc.sentLines(); len(got) != 1 {
		t.Fatalf("refused requests reached the provider: %q", got)
	}

	// 5. The session ends: the header says so, and with no provider left the
	// supervisor reports it so the backend can exit.
	s.SetLoggedOut("chat")
	close(svc.loggedOut)
	pull("the logged-out header", has("● logged out: restart to link again"))
	select {
	case o := <-ended:
		if o != provider.LoggedOut {
			t.Fatalf("outcome = %v, want LoggedOut", o)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the supervisor did not notice the logout")
	}
}
