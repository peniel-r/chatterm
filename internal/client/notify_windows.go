//go:build windows

package client

import (
	"os/exec"
	"strings"
	"syscall"

	"go.mau.fi/whatsmeow/types"

	"github.com/peniel-r/chatterm/internal/state"
	apptypes "github.com/peniel-r/chatterm/internal/types"
)

// notifySend is checked by tests (blanked to stay silent).
var notifySend = "powershell.exe"

// notifyDesktop shows a Windows toast notification for an incoming message.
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
	esc := func(v string) string {
		r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\"", "&quot;", "'", "''")
		return r.Replace(v)
	}
	script := `$null = [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime];` +
		`$null = [Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime];` +
		`$xml = New-Object Windows.Data.Xml.Dom.XmlDocument;` +
		`$xml.LoadXml('<toast><visual><binding template="ToastText02"><text id="1">` + esc(title) + `</text><text id="2">` + esc(body) + `</text></binding></visual></toast>');` +
		`$toast = [Windows.UI.Notifications.ToastNotification]::new($xml);` +
		`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('Chatterm').Show($toast)`
	cmd := exec.Command(notifySend, "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		s.Logger.Debug("Desktop notification failed: " + err.Error())
		return
	}
	go cmd.Wait()
}
