package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/StarGames2025/Logger"

	"github.com/peniel-r/chatterm/internal/types"
)

// Saving and reopening keeps quotes and reactions, and a re-delivered copy
// without them does not clear them.
func TestQuoteAndReactionsSurviveReopen(t *testing.T) {
	dir, err := os.MkdirTemp("", "db-test") // logger keeps its file open
	if err != nil {
		t.Fatal(err)
	}
	logger, err := Logger.NewLogger(Logger.ERROR, filepath.Join(dir, "test.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())

	s, err := NewStore(logger)
	if err != nil {
		t.Fatal(err)
	}
	msg := types.Message{ID: "1", Content: "sure", Timestamp: time.Unix(1700000000, 0),
		Quote: "Alice: lunch?", Reactions: map[string]string{"me": "👍"}}
	s.PersistMessage("c", msg)
	msg.Quote, msg.Reactions = "", nil
	s.PersistMessage("c", msg)
	s.Close()

	s, err = NewStore(logger)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if v := s.Setting("read_receipts", "on"); v != "on" {
		t.Fatalf("unset setting should give the default, got %q", v)
	}
	s.SetSetting("read_receipts", "off")
	if v := s.Setting("read_receipts", "on"); v != "off" {
		t.Fatalf("setting not saved, got %q", v)
	}
	got := s.LoadAllMessages()["c"]
	if len(got) != 1 || got[0].Quote != "Alice: lunch?" || got[0].Reactions["me"] != "👍" {
		t.Fatalf("quote or reactions lost: %+v", got)
	}
}

// A database from before chat IDs were namespaced gets the "wa:" prefix on
// every chat ID exactly once, and keeps its messages and edit history.
func TestLegacyChatIDsGetNamespaced(t *testing.T) {
	dir, err := os.MkdirTemp("", "db-test") // logger keeps its file open
	if err != nil {
		t.Fatal(err)
	}
	logger, err := Logger.NewLogger(Logger.ERROR, filepath.Join(dir, "test.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())

	legacy, err := sql.Open("sqlite3", "file:messages.db")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range append(append([]string{}, schema...),
		`INSERT INTO chats(jid, name, is_group) VALUES('111@s.whatsapp.net', 'Alice', 0), ('4915-1377@g.us', 'Team', 1)`,
		`INSERT INTO messages(id, chat_jid, sender_jid, content, timestamp) VALUES('m1', '111@s.whatsapp.net', '111@s.whatsapp.net', 'hi', 1700000000)`,
		`INSERT INTO message_edits(chat_jid, msg_id, content, timestamp) VALUES('111@s.whatsapp.net', 'm1', 'hello', 1699999999)`,
	) {
		if _, err := legacy.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	legacy.Close()

	for range 2 { // the second open must not prefix again
		s, err := NewStore(logger)
		if err != nil {
			t.Fatal(err)
		}
		chats := map[string]types.ChatItem{}
		for _, c := range s.LoadChats() {
			chats[c.ID] = c
		}
		alice, team := chats["wa:111@s.whatsapp.net"], chats["wa:4915-1377@g.us"]
		if len(chats) != 2 || alice.Handle != "111" || alice.Name != "Alice" || team.Handle != "4915-1377" || !team.IsGroup {
			t.Fatalf("chats = %+v", chats)
		}
		msgs := s.LoadAllMessages()
		got := msgs["wa:111@s.whatsapp.net"]
		if len(msgs) != 1 || len(got) != 1 || got[0].SenderID != "111@s.whatsapp.net" || len(got[0].Edits) != 1 {
			t.Fatalf("messages = %+v", msgs)
		}
		s.Close()
	}
}
