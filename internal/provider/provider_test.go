package provider

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestKeySplitRoundTrip(t *testing.T) {
	// WhatsApp JIDs with a device part contain ':' themselves: only the first one separates.
	for _, native := range []string{"491701234567@s.whatsapp.net", "491701234567:12@s.whatsapp.net", ""} {
		id, got, ok := Split(Key("wa", native))
		if !ok || id != "wa" || got != native {
			t.Errorf("Split(Key(wa, %q)) = %q, %q, %v", native, id, got, ok)
		}
	}
	if _, _, ok := Split("491701234567@s.whatsapp.net"); ok {
		t.Error("a legacy key without prefix must not parse as namespaced")
	}
}

type fake struct {
	Provider
	id string
}

func (f fake) ID() string { return f.id }

func TestRegistryRouting(t *testing.T) {
	r := NewRegistry()
	r.Register(fake{id: "wa"})
	r.Register(fake{id: "discord"})

	p, native, err := r.ForChat("discord:123:456")
	if err != nil || p.ID() != "discord" || native != "123:456" {
		t.Fatalf("ForChat = %v, %q, %v", p, native, err)
	}
	if _, _, err := r.ForChat("teams:x"); err == nil {
		t.Error("unknown provider must be an error")
	}
	if _, _, err := r.ForChat("noprefix"); err == nil {
		t.Error("key without prefix must be an error")
	}
	if all := r.All(); len(all) != 2 || all[0].ID() != "wa" || all[1].ID() != "discord" {
		t.Errorf("All must keep registration order, got %v", all)
	}
}

type life struct {
	Provider
	id        string
	startErr  error
	loggedOut chan struct{}
	stopped   chan struct{}
}

func newLife(id string, startErr error) *life {
	return &life{id: id, startErr: startErr, loggedOut: make(chan struct{}), stopped: make(chan struct{})}
}

func (l *life) ID() string                        { return l.id }
func (l *life) Start(context.Context, Host) error { return l.startErr }
func (l *life) Stop()                             { close(l.stopped) }
func (l *life) LoggedOut() <-chan struct{}        { return l.loggedOut }

// failedStarts receives what Run reports through onFail.
var failedStarts = make(chan string, 8)

type nopLog struct{}

func (nopLog) Info(...string)    {}
func (nopLog) Warning(...string) {}
func (nopLog) Error(...string)   {}

func runIn(t *testing.T, r *Registry, stop <-chan struct{}) (chan Outcome, chan error) {
	t.Helper()
	out, errs := make(chan Outcome, 1), make(chan error, 1)
	go func() {
		o, err := r.Run(context.Background(), nil, stop, nopLog{}, func(id string, err error) { failedStarts <- id + ": " + err.Error() })
		out <- o
		errs <- err
	}()
	return out, errs
}

func wait[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// One provider logging out does not stop the others; the backend ends when
// the last one is gone, and every provider is stopped then.
func TestRunKeepsOtherProvidersWhenOneLogsOut(t *testing.T) {
	a, b := newLife("a", nil), newLife("b", nil)
	r := NewRegistry()
	r.Register(a)
	r.Register(b)
	out, errs := runIn(t, r, make(chan struct{}))

	close(a.loggedOut)
	select {
	case o := <-out:
		t.Fatalf("Run returned %v while b is still running", o)
	case <-time.After(100 * time.Millisecond):
	}
	close(b.loggedOut)
	if o := wait(t, out, "Run"); o != LoggedOut {
		t.Fatalf("outcome = %v, want LoggedOut", o)
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	wait(t, a.stopped, "a to be stopped")
	wait(t, b.stopped, "b to be stopped")
}

func TestRunFailureWhenNoneIsLeft(t *testing.T) {
	boom := errors.New("boom")
	a, b := newLife("a", boom), newLife("b", nil)
	r := NewRegistry()
	r.Register(a)
	r.Register(b)
	out, errs := runIn(t, r, make(chan struct{}))

	close(b.loggedOut) // a failed, b logged out: nobody is left
	if o := wait(t, out, "Run"); o != Failed {
		t.Fatalf("outcome = %v, want Failed", o)
	}
	if err := <-errs; !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	if got := wait(t, failedStarts, "the failure report"); got != "a: boom" {
		t.Fatalf("reported %q, want the provider and why it failed", got)
	}
}

func TestRunStops(t *testing.T) {
	a := newLife("a", nil)
	r := NewRegistry()
	r.Register(a)
	stop := make(chan struct{})
	out, _ := runIn(t, r, stop)
	close(stop)
	if o := wait(t, out, "Run"); o != Stopped {
		t.Fatalf("outcome = %v, want Stopped", o)
	}
	wait(t, a.stopped, "a to be stopped")
}
