package routeros

import (
	"context"
	"strings"
)

// MaxInflight is how many REST calls one device has open at once.
const MaxInflight = 2

// CPUResources are the resources whose GET runs alone on the device, so the
// load they report does not include the agent's own calls.
var CPUResources = []string{"system/resource", "system/resource/cpu"}

func isCPURead(method, resource string) bool {
	if method != "GET" {
		return false
	}
	resource = strings.Trim(resource, "/")
	for _, r := range CPUResources {
		if r == resource {
			return true
		}
	}
	return false
}

type waiter struct {
	exclusive bool
	granted   bool
	ready     chan struct{}
}

type gate struct {
	inflight  int
	exclusive bool
	queue     []*waiter
}

func (g *gate) fits(w *waiter) bool {
	if w.exclusive {
		return g.inflight == 0
	}
	return g.inflight < MaxInflight && !g.exclusive
}

// dispatch grants slots to the head of the queue while it fits. A waiter never
// passes the one in front of it.
func (g *gate) dispatch() {
	for len(g.queue) > 0 && g.fits(g.queue[0]) {
		w := g.queue[0]
		g.queue = g.queue[1:]
		w.granted = true
		g.inflight++
		g.exclusive = w.exclusive
		close(w.ready)
	}
}

func (g *gate) idle() bool { return g.inflight == 0 && len(g.queue) == 0 }

// acquire waits in the device's FIFO queue for a slot. It returns ctx.Err()
// when ctx ends first. The returned function frees the slot.
func (f *Fleet) acquire(ctx context.Context, host string, exclusive bool) (func(), error) {
	w := &waiter{exclusive: exclusive, ready: make(chan struct{})}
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
		return func() { f.release(host, g, w) }, nil
	case <-ctx.Done():
	}
	f.gateMu.Lock()
	if w.granted {
		f.gateMu.Unlock()
		f.release(host, g, w)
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

func (f *Fleet) release(host string, g *gate, w *waiter) {
	f.gateMu.Lock()
	defer f.gateMu.Unlock()
	g.inflight--
	if w.exclusive {
		g.exclusive = false
	}
	g.dispatch()
	f.drop(host, g)
}

func (f *Fleet) drop(host string, g *gate) {
	if g.idle() && f.gates[host] == g {
		delete(f.gates, host)
	}
}
