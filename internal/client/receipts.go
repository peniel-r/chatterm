package client

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/types"

)

// sendReadReceipts tells the senders that the last n incoming messages of a
// chat were read (blue ticks), unless read receipts are turned off. It runs
// in the background.
func sendReadReceipts(w *WhatsApp, chat types.JID, n int) {
	if n <= 0 || w.wa == nil || !w.s.ReadReceipts() {
		return
	}
	// WhatsApp takes one receipt per sender (it matters in groups).
	bySender := map[types.JID][]types.MessageID{}
	msgs := w.s.Messages(chatKey(chat))
	for i := len(msgs) - 1; i >= 0 && n > 0; i-- {
		if m := msgs[i]; !m.FromMe && !m.IsPlaceholder() {
			sender := senderJID(m.SenderID)
			bySender[sender] = append(bySender[sender], m.ID)
			n--
		}
	}
	go func() {
		for sender, ids := range bySender {
			if err := w.wa.MarkRead(context.Background(), ids, time.Now(), chat, sender); err != nil {
				w.s.Logger.Warning("Failed to send read receipt to " + chat.String() + ": " + err.Error())
			}
		}
	}()
}
