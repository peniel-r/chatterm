package client

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/StarGames2025/Logger"
	_ "github.com/mattn/go-sqlite3" // the driver of whatsmeow's session store
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/peniel-r/chatterm/internal/provider"
	"github.com/peniel-r/chatterm/internal/state"
)

// Why Open can fail, to tell the causes apart (errors.Is).
var (
	ErrStoreInit   = errors.New("DB init failed")
	ErrDeviceStore = errors.New("Device store error")
)

// WhatsApp is the WhatsApp provider: a whatsmeow client whose events feed the
// application state.
type WhatsApp struct {
	s  *state.AppState
	wa *whatsmeow.Client // nil in tests that never reach the network

	contactNames sync.Map // JID string → saved address book name ("" if none)

	loggedOut     chan struct{} // closed when WhatsApp ends the session
	loggedOutOnce sync.Once
}

var _ provider.Provider = (*WhatsApp)(nil)

// New returns the WhatsApp provider for an existing whatsmeow client. It does
// not hook the client's events up: Open does.
func New(s *state.AppState, wa *whatsmeow.Client) *WhatsApp {
	return &WhatsApp{s: s, wa: wa, loggedOut: make(chan struct{})}
}

// Open opens the session store (whatsapp.db in the current folder) and creates
// the client, ready for Start.
func Open(ctx context.Context, s *state.AppState) (*WhatsApp, error) {
	s.Logger.Info("Initialising device store...")
	container, err := sqlstore.New(ctx, "sqlite3", "file:whatsapp.db?_foreign_keys=on", waLog.Stdout("Database", "ERROR", true))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStoreInit, err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDeviceStore, err)
	}
	s.Logger.Info("Creating WhatsApp client...")
	wa := whatsmeow.NewClient(device, waLog.Stdout("Client", "ERROR", true))
	// Also emit app state events (e.g. pins) for full syncs, not only for
	// changes, so the pin order is known right after pairing.
	wa.EmitAppStateEventsOnFullSync = true
	w := New(s, wa)
	wa.AddEventHandler(eventHandler(w))
	return w, nil
}

func (w *WhatsApp) ID() string   { return provider.WhatsApp }
func (w *WhatsApp) Name() string { return "WhatsApp" }
func (w *WhatsApp) Tag() string  { return "W" }

func (w *WhatsApp) PairingHelp() string {
	return "On your phone open WhatsApp → Linked Devices → Link a Device and scan:"
}

func (w *WhatsApp) LoggedOut() <-chan struct{} { return w.loggedOut }

// endSession records that WhatsApp ended the session.
func (w *WhatsApp) endSession() {
	w.s.SetLoggedOut(provider.WhatsApp)
	w.loggedOutOnce.Do(func() { close(w.loggedOut) })
}

// Start connects, pairing first if there is no session, and loads the chats.
func (w *WhatsApp) Start(ctx context.Context, host provider.Host) error {
	useLatestWAVersion(ctx, w.s.Logger)
	if err := w.connect(ctx, host); err != nil {
		return err
	}
	// Let the connection settle before loading chats.
	select {
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := loadChats(w, ctx); err != nil {
		w.s.Logger.Warning("Partial chat load: " + err.Error())
	}
	w.s.Notify()
	return nil
}

// Stop disconnects.
func (w *WhatsApp) Stop() {
	w.wa.Disconnect()
	w.s.Logger.Info("WhatsApp client disconnected")
}

// useLatestWAVersion asks WhatsApp Web for its current version. WhatsApp
// rejects clients that report an outdated version (405), so this keeps pairing
// working across version bumps; on failure the built-in version is kept.
func useLatestWAVersion(ctx context.Context, logger *Logger.Logger) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	v, err := whatsmeow.GetLatestVersion(ctx, nil)
	if err != nil {
		logger.Warning("Could not fetch latest WhatsApp Web version, using built-in: " + err.Error())
		return
	}
	logger.Info("Using WhatsApp Web version " + v.String())
	store.SetWAVersion(*v)
}

// connect connects the client. Without a session it pairs: once a frontend
// is connected (it shows the QR code), and again after each timeout.
func (w *WhatsApp) connect(ctx context.Context, host provider.Host) error {
	logger := w.s.Logger
	if w.wa.Store.ID != nil {
		logger.Info("Existing session found, reconnecting...")
		if err := w.wa.Connect(); err != nil {
			return fmt.Errorf("connect failed: %w", err)
		}
		return nil
	}
	defer w.s.SetQR(provider.WhatsApp, "")
	for {
		logger.Info("No session: waiting for a frontend to show the QR code...")
		host.WaitClient()
		qrCh, err := w.wa.GetQRChannel(ctx)
		if err != nil {
			return fmt.Errorf("QR channel failed: %w", err)
		}
		if err := w.wa.Connect(); err != nil {
			return fmt.Errorf("connect failed: %w", err)
		}
		for evt := range qrCh {
			switch evt.Event {
			case "code":
				w.s.SetQR(provider.WhatsApp, QRText(evt.Code))
			case "success":
				logger.Info("QR code login successful")
				return nil
			case whatsmeow.QRChannelClientOutdated.Event:
				w.wa.Disconnect()
				return fmt.Errorf("WhatsApp rejected this client as outdated (405): update go.mau.fi/whatsmeow and rebuild")
			case whatsmeow.QRChannelTimeout.Event:
				logger.Info("QR code timed out, starting over")
				w.wa.Disconnect()
				w.s.SetQR(provider.WhatsApp, "")
			default:
				// error or an unexpected event: pairing cannot continue.
				w.wa.Disconnect()
				if evt.Error != nil {
					return fmt.Errorf("QR login failed: %s: %w", evt.Event, evt.Error)
				}
				return fmt.Errorf("QR login failed: %s", evt.Event)
			}
		}
	}
}

// contactName returns the name the user saved for jid in their address book,
// or "". LIDs are looked up by their phone number. Results are cached because
// the TUI asks for every visible message on every render.
func (w *WhatsApp) contactName(jid types.JID) string {
	if jid.IsEmpty() || w.wa == nil || w.wa.Store == nil || w.wa.Store.Contacts == nil {
		return ""
	}
	key := jid.String()
	if name, ok := w.contactNames.Load(key); ok {
		return name.(string)
	}
	ctx := context.Background()
	jid = jid.ToNonAD()
	if jid.Server == types.HiddenUserServer && w.wa.Store.LIDs != nil {
		if pn, err := w.wa.Store.LIDs.GetPNForLID(ctx, jid); err == nil && !pn.IsEmpty() {
			jid = pn.ToNonAD()
		}
	}
	info, _ := w.wa.Store.Contacts.GetContact(ctx, jid)
	w.contactNames.Store(key, info.FullName)
	return info.FullName
}

// forgetContactNames drops cached contact names after contacts or LID
// mappings changed.
func (w *WhatsApp) forgetContactNames() {
	w.contactNames.Clear()
}
