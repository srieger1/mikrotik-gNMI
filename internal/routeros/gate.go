package routeros

import (
	"context"
	"time"
)

// MaxInflight is how many REST calls one device has open at once.
const MaxInflight = 2

type waiter struct {
	granted bool
	ready   chan struct{}
}

type gate struct {
	inflight int
	queue    []*waiter
}

func (g *gate) fits() bool { return g.inflight < MaxInflight }

// dispatch grants slots to the head of the queue while it fits. A waiter never
// passes the one in front of it.
func (g *gate) dispatch() {
	for len(g.queue) > 0 && g.fits() {
		w := g.queue[0]
		g.queue = g.queue[1:]
		w.granted = true
		g.inflight++
		close(w.ready)
	}
}

func (g *gate) idle() bool { return g.inflight == 0 && len(g.queue) == 0 }

// acquire waits in the device's FIFO queue for a slot. It returns ctx.Err()
// when ctx ends first. The returned function frees the slot.
func (f *Fleet) acquire(ctx context.Context, host, target string) (func(), error) {
	w := &waiter{ready: make(chan struct{})}
	f.gateMu.Lock()
	if f.gates == nil {
		f.gates = map[string]*gate{}
	}
	g := f.gates[host]
	if g == nil {
		g = &gate{}
		f.gates[host] = g
	}
	g.queue = append(g.queue, w)
	g.dispatch()
	f.gateMu.Unlock()

	select {
	case <-w.ready:
		return func() { f.release(host, g) }, nil
	default:
	}

	f.Metrics.GateQueued(target)
	start := time.Now()
	select {
	case <-w.ready:
		f.Metrics.GateWaited(target, time.Since(start))
		return func() { f.release(host, g) }, nil
	case <-ctx.Done():
	}
	f.Metrics.GateWaited(target, time.Since(start))
	f.gateMu.Lock()
	if w.granted {
		f.gateMu.Unlock()
		f.release(host, g)
		return nil, ctx.Err()
	}
	for i, q := range g.queue {
		if q == w {
			g.queue = append(g.queue[:i], g.queue[i+1:]...)
			break
		}
	}
	g.dispatch()
	f.drop(host, g)
	f.gateMu.Unlock()
	return nil, ctx.Err()
}

func (f *Fleet) release(host string, g *gate) {
	f.gateMu.Lock()
	defer f.gateMu.Unlock()
	g.inflight--
	g.dispatch()
	f.drop(host, g)
}

func (f *Fleet) drop(host string, g *gate) {
	if g.idle() && f.gates[host] == g {
		delete(f.gates, host)
	}
}
