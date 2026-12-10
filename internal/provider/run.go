package provider

import (
	"context"
	"errors"
)

// Logger is where Run reports; the application's logger satisfies it.
type Logger interface {
	Info(...string)
	Warning(...string)
	Error(...string)
}

// Outcome is why Run returned.
type Outcome int

const (
	// Stopped: the stop channel was closed.
	Stopped Outcome = iota
	// LoggedOut: every provider's session ended.
	LoggedOut
	// Failed: no provider is left and at least one failed to start.
	Failed
)

// Run starts every provider, each on its own, and blocks until the stop
// channel is closed or none is left: a provider is gone once it failed to
// start or its session ended, and the others keep running without it. The
// error is set for Failed. onFail (if not nil) is told why a provider failed
// to start. Run stops all providers before it returns.
func (r *Registry) Run(ctx context.Context, host Host, stop <-chan struct{}, log Logger, onFail func(id string, err error)) (Outcome, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type gone struct {
		id  string
		err error // nil: logged out
	}
	events := make(chan gone, 2*len(r.order))
	for _, p := range r.All() {
		defer p.Stop()
		go func() {
			if err := p.Start(ctx, host); err != nil {
				events <- gone{p.ID(), err}
			}
		}()
		go func() {
			select {
			case <-p.LoggedOut():
				events <- gone{p.ID(), nil}
			case <-ctx.Done():
			}
		}()
	}

	var failures []error
	finished := map[string]bool{}
	for remaining := len(r.order); remaining > 0; {
		select {
		case e := <-events:
			if finished[e.id] {
				continue // a provider that failed to start can not also log out
			}
			finished[e.id] = true
			remaining--
			if e.err != nil {
				log.Error(e.id + ": " + e.err.Error())
				if onFail != nil {
					onFail(e.id, e.err)
				}
				failures = append(failures, e.err)
				continue
			}
			log.Warning(e.id + ": logged out")
		case <-stop:
			return Stopped, nil
		}
	}
	if len(failures) > 0 {
		return Failed, errors.Join(failures...)
	}
	return LoggedOut, nil
}
