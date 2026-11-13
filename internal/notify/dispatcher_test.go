package notify

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stuckNotifier blocks every delivery until release is closed.
type stuckNotifier struct {
	in      chan struct{}
	release chan struct{}
	calls   atomic.Int32
	err     error
}

func newStuck() *stuckNotifier {
	return &stuckNotifier{in: make(chan struct{}, 8), release: make(chan struct{})}
}

func (n *stuckNotifier) Notify(context.Context, Message) error {
	n.calls.Add(1)
	n.in <- struct{}{}
	<-n.release
	return n.err
}

func TestDispatcherPassesResultThrough(t *testing.T) {
	want := errors.New("no service")
	var got Message
	d := NewDispatcher(Func(func(_ context.Context, m Message) error { got = m; return want }), nil)
	if err := d.Notify(context.Background(), Message{ID: "a", Title: "t"}); !errors.Is(err, want) || got.ID != "a" {
		t.Fatalf("Notify = %v, message %+v", err, got)
	}
	ok := NewDispatcher(Func(func(context.Context, Message) error { return nil }), nil)
	if err := ok.Notify(context.Background(), Message{}); err != nil {
		t.Fatal(err)
	}
}

func TestDispatcherReleaseFreesWaitersAndRejectsNew(t *testing.T) {
	n := newStuck()
	d := NewDispatcher(n, nil)
	t.Cleanup(func() { close(n.release) })

	res := make(chan error, 1)
	go func() { res <- d.Notify(context.Background(), Message{ID: "a"}) }()
	<-n.in
	d.Release()
	select {
	case err := <-res:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("released caller got %v, want ErrClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Release did not free the waiting caller")
	}
	if err := d.Notify(context.Background(), Message{ID: "b"}); !errors.Is(err, ErrClosed) {
		t.Errorf("Notify after Release = %v, want ErrClosed", err)
	}
	if n.calls.Load() != 1 {
		t.Errorf("inner called %d times, want 1 (none after Release)", n.calls.Load())
	}
}

func TestDispatcherCallerContext(t *testing.T) {
	n := newStuck()
	d := NewDispatcher(n, nil)
	t.Cleanup(func() { close(n.release) })
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan error, 1)
	go func() { res <- d.Notify(ctx, Message{}) }()
	<-n.in
	cancel()
	select {
	case err := <-res:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a canceled caller kept waiting")
	}
	if err := d.Notify(ctx, Message{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Notify with a done context = %v", err)
	}
}

func TestDispatcherShutdownClosesOnceWhenIdle(t *testing.T) {
	var closes atomic.Int32
	d := NewDispatcher(Func(func(context.Context, Message) error { return nil }), func() { closes.Add(1) })
	if err := d.Notify(context.Background(), Message{}); err != nil {
		t.Fatal(err)
	}
	if !d.Shutdown(time.Second) || !d.Shutdown(time.Second) {
		t.Fatal("Shutdown reported a stuck delivery")
	}
	if closes.Load() != 1 {
		t.Errorf("close ran %d times, want 1", closes.Load())
	}
}

// A delivery that ends during the wait is waited for, and only then the
// notifier is closed: close never runs next to a delivery.
func TestDispatcherShutdownWaitsForDeliveryThenCloses(t *testing.T) {
	n := newStuck()
	var closes atomic.Int32
	var ranWhileDelivering atomic.Bool
	d := NewDispatcher(n, func() {
		select {
		case <-n.release:
		default:
			ranWhileDelivering.Store(true)
		}
		closes.Add(1)
	})
	go d.Notify(context.Background(), Message{})
	<-n.in
	go func() { time.Sleep(100 * time.Millisecond); close(n.release) }()
	if !d.Shutdown(5 * time.Second) {
		t.Fatal("Shutdown gave up although the delivery ended")
	}
	if closes.Load() != 1 || ranWhileDelivering.Load() {
		t.Errorf("close ran %d times, while delivering: %v", closes.Load(), ranWhileDelivering.Load())
	}
}

func TestDispatcherShutdownBoundedWithStuckDelivery(t *testing.T) {
	n := newStuck()
	var closes atomic.Int32
	d := NewDispatcher(n, func() { closes.Add(1) })
	t.Cleanup(func() { close(n.release) })
	go d.Notify(context.Background(), Message{})
	<-n.in

	const wait = 200 * time.Millisecond
	start := time.Now()
	if d.Shutdown(wait) {
		t.Fatal("Shutdown reported drained with a stuck delivery")
	}
	if took := time.Since(start); took < wait-20*time.Millisecond || took > wait+2*time.Second {
		t.Errorf("Shutdown took %v, want about %v", took, wait)
	}
	if closes.Load() != 0 {
		t.Error("close ran although a delivery was stuck")
	}
	if d.Shutdown(-time.Second) {
		t.Error("a negative wait did not report the stuck delivery")
	}
}

// Shutdown may be called from several goroutines: close runs once, and the
// race detector sees no unsynchronized access.
func TestDispatcherConcurrentShutdown(t *testing.T) {
	var closes atomic.Int32
	d := NewDispatcher(Func(func(context.Context, Message) error { return nil }), func() { closes.Add(1) })
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !d.Shutdown(time.Second) {
				t.Error("Shutdown reported a stuck delivery")
			}
		}()
	}
	wg.Wait()
	if closes.Load() != 1 {
		t.Errorf("close ran %d times, want 1", closes.Load())
	}
}
