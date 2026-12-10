//go:build !windows

package client

import (
	"os/exec"

	"go.mau.fi/whatsmeow/types"

	"github.com/peniel-r/chatterm/internal/state"
	apptypes "github.com/peniel-r/chatterm/internal/types"
)

// notifySend is the notifier binary; tests blank it to stay silent.
var notifySend = "notify-send"

// notifyDesktop shows a desktop notification for an incoming message.
// shortcut: needs notify-send (libnotify) on PATH; silently skipped otherwise.
func notifyDesktop(s *state.AppState, chatJID types.JID, msg apptypes.Message) {
	if notifySend == "" {
		return
	}
	title, body := msg.Sender, msg.Content
	if chat, ok := s.Chat(chatJID.String()); ok && chat.Name != "" {
		title = chat.Name
		if chat.IsGroup {
			body = msg.Sender + ": " + body
		}
	}
	cmd := exec.Command(notifySend, "-a", "Chatterm", "--", title, body)
	if err := cmd.Start(); err != nil {
		s.Logger.Debug("Desktop notification failed: " + err.Error())
		return
	}
	go cmd.Wait() // reap the process
}
