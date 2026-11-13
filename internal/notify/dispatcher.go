package notify

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrClosed is returned by a Dispatcher that is shutting down.
var ErrClosed = errors.New("notify: dispatcher is closed")

// Dispatcher is the one bounded path every desktop notification of the
// application takes (budget and update messages alike).
//
// A delivery can sit for minutes on something the application does not
// control (macOS keeps the first one waiting for the user to answer the
// permission dialog). The Dispatcher makes sure nothing else waits that long:
//
//   - Notify returns as soon as the delivery ends, the caller's context is
//     done, or the Dispatcher is released (Release, Shutdown), whichever comes
//     first. A caller that was released gets ErrClosed and treats the message
//     as not delivered.
//   - Shutdown rejects new deliveries, releases the waiting callers and waits
//     for the deliveries still running for at most the given time. The
//     notifier's close function runs only when they ended, so it never runs
//     concurrently with a delivery; when one is stuck it is skipped (the
//     process is going away).
//
// It is safe for concurrent use.
type Dispatcher struct {
	inner Notifier
	close func()

	mu       sync.Mutex
	released bool
	done     chan struct{} // closed by Release
	running  int           // deliveries in flight
	waiters  []chan struct{}
}

// NewDispatcher returns a Dispatcher for inner. closeInner, which may be nil,
// releases the resources of inner (see Shutdown).
func NewDispatcher(inner Notifier, closeInner func()) *Dispatcher {
	return &Dispatcher{inner: inner, close: closeInner, done: make(chan struct{})}
}

var _ Notifier = (*Dispatcher)(nil)

// Notify implements Notifier.
func (d *Dispatcher) Notify(ctx context.Context, m Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	d.mu.Lock()
	if d.released {
		d.mu.Unlock()
		return ErrClosed
	}
	d.running++
	d.mu.Unlock()

	res := make(chan error, 1)
	go func() {
		err := d.inner.Notify(ctx, m)
		res <- err
		d.finish()
	}()
	select {
	case err := <-res:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-d.done:
		return ErrClosed
	}
}

func (d *Dispatcher) finish() {
	d.mu.Lock()
	d.running--
	if d.running == 0 {
		for _, w := range d.waiters {
			close(w)
		}
		d.waiters = nil
	}
	d.mu.Unlock()
}

// Release rejects new deliveries and returns the callers that are waiting for
// one. It never waits.
func (d *Dispatcher) Release() {
	d.mu.Lock()
	if !d.released {
		d.released = true
		close(d.done)
	}
	d.mu.Unlock()
}

func (d *Dispatcher) idle() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	ch := make(chan struct{})
	if d.running == 0 {
		close(ch)
		return ch
	}
	d.waiters = append(d.waiters, ch)
	return ch
}

// Shutdown releases the Dispatcher (see Release), waits at most wait for the
// deliveries in flight and then, if they ended, runs the close function of the
// notifier. It reports whether they ended; false means one is stuck and the
// close function was skipped. Shutdown may be called more than once.
func (d *Dispatcher) Shutdown(wait time.Duration) (drained bool) {
	d.Release()
	if wait < 0 {
		wait = 0
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-d.idle():
	case <-timer.C:
		// A delivery that ended just now still counts.
		select {
		case <-d.idle():
		default:
			return false
		}
	}
	d.mu.Lock()
	f := d.close
	d.close = nil // once, however many Shutdown calls there are
	d.mu.Unlock()
	if f != nil {
		f()
	}
	return true
}
