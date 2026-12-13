package routeros

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/n4tash4/mikrotik-gNMI/internal/metrics"
)

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

func queued(f *Fleet, host string) int {
	f.gateMu.Lock()
	defer f.gateMu.Unlock()
	if g := f.gates[host]; g != nil {
		return len(g.queue)
	}
	return 0
}

func gateCount(f *Fleet) int {
	f.gateMu.Lock()
	defer f.gateMu.Unlock()
	return len(f.gates)
}

func mustAcquire(t *testing.T, f *Fleet, ctx context.Context) func() {
	t.Helper()
	rel, err := f.acquire(ctx, "h", "t")
	if err != nil {
		t.Error(err)
		return func() {}
	}
	return rel
}

func TestGateCapsInflightAtTwo(t *testing.T) {
	f := &Fleet{Metrics: metrics.New()}
	var cur, peak atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel := mustAcquire(t, f, context.Background())
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			cur.Add(-1)
			rel()
		}()
	}
	wg.Wait()
	if peak.Load() != MaxInflight {
		t.Errorf("peak in flight = %d, want %d", peak.Load(), MaxInflight)
	}
	if gateCount(f) != 0 {
		t.Error("gate left after all calls ended")
	}
}

func TestGateNoDeadlock(t *testing.T) {
	f := &Fleet{Metrics: metrics.New()}
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					rel := mustAcquire(t, f, context.Background())
					time.Sleep(50 * time.Microsecond)
					rel()
				}
			}()
		}
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock")
	}
}

func TestGateDeadlineLeavesQueueAndFreesSlot(t *testing.T) {
	f := &Fleet{Metrics: metrics.New()}
	bg := context.Background()
	r1 := mustAcquire(t, f, bg)
	r2 := mustAcquire(t, f, bg)
	ctx, cancel := context.WithTimeout(bg, 20*time.Millisecond)
	defer cancel()
	if _, err := f.acquire(ctx, "h", "t"); err != context.DeadlineExceeded {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if queued(f, "h") != 0 {
		t.Error("expired waiter is still queued")
	}
	r1()
	r3 := mustAcquire(t, f, bg)
	r2()
	r3()
	if gateCount(f) != 0 {
		t.Error("slot leaked")
	}
}

func TestExpiredRequestSendsNothing(t *testing.T) {
	c := testClient(t)
	var holds []func()
	for range MaxInflight {
		hold, err := c.fleet.acquire(context.Background(), c.host, c.target)
		if err != nil {
			t.Fatal(err)
		}
		holds = append(holds, hold)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	ctx, n := WithCounter(ctx)
	if _, err := c.Rows(ctx, "interface"); err != context.DeadlineExceeded {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if n.Calls() != 0 {
		t.Errorf("calls = %d, want 0", n.Calls())
	}
	for _, hold := range holds {
		hold()
	}
	if _, err := c.Rows(context.Background(), "system/resource"); err != nil {
		t.Fatal(err)
	}
}

func gateCounters(t *testing.T, f *Fleet) (waits, seconds float64) {
	t.Helper()
	rec := httptest.NewRecorder()
	f.Metrics.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	for _, l := range strings.Split(rec.Body.String(), "\n") {
		if v, ok := strings.CutPrefix(l, `mikrotik_gnmi_rest_gate_waits_total{target="t"} `); ok {
			waits, _ = strconv.ParseFloat(v, 64)
		}
		if v, ok := strings.CutPrefix(l, `mikrotik_gnmi_rest_gate_wait_seconds_total{target="t"} `); ok {
			seconds, _ = strconv.ParseFloat(v, 64)
		}
	}
	return waits, seconds
}

func TestGateWaitCounterIgnoresCallsThatGetASlot(t *testing.T) {
	f := &Fleet{Metrics: metrics.New()}
	bg := context.Background()
	r1 := mustAcquire(t, f, bg)
	r2 := mustAcquire(t, f, bg)
	r1()
	r2()
	r3 := mustAcquire(t, f, bg)
	r3()
	if w, s := gateCounters(t, f); w != 0 || s != 0 {
		t.Errorf("waits = %v, seconds = %v, want 0 and 0", w, s)
	}
}

func TestGateWaitCounterCountsQueuedCalls(t *testing.T) {
	f := &Fleet{Metrics: metrics.New()}
	bg := context.Background()
	r1 := mustAcquire(t, f, bg)
	r2 := mustAcquire(t, f, bg)
	got := make(chan func())
	go func() { got <- mustAcquire(t, f, bg) }()
	waitFor(t, func() bool { return queued(f, "h") == 1 })
	time.Sleep(20 * time.Millisecond)
	r1()
	r3 := <-got
	r2()
	r3()
	w, s := gateCounters(t, f)
	if w != 1 {
		t.Errorf("waits = %v, want 1", w)
	}
	if s < 0.02 {
		t.Errorf("seconds = %v, want at least 0.02", s)
	}
}

func TestGateWaitCounterCountsCallsThatGiveUp(t *testing.T) {
	f := &Fleet{Metrics: metrics.New()}
	bg := context.Background()
	r1 := mustAcquire(t, f, bg)
	r2 := mustAcquire(t, f, bg)
	ctx, cancel := context.WithTimeout(bg, 20*time.Millisecond)
	defer cancel()
	if _, err := f.acquire(ctx, "h", "t"); err != context.DeadlineExceeded {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	r1()
	r2()
	if w, s := gateCounters(t, f); w != 1 || s < 0.02 {
		t.Errorf("waits = %v, seconds = %v, want 1 and at least 0.02", w, s)
	}
}
