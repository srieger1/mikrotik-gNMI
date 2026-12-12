package routeros

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

func mustAcquire(t *testing.T, f *Fleet, ctx context.Context, exclusive bool) func() {
	t.Helper()
	rel, err := f.acquire(ctx, "h", exclusive)
	if err != nil {
		t.Error(err)
		return func() {}
	}
	return rel
}

func TestGateCapsInflightAtTwo(t *testing.T) {
	f := &Fleet{}
	var cur, peak atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel := mustAcquire(t, f, context.Background(), false)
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

func TestGateExclusiveRunsAlone(t *testing.T) {
	f := &Fleet{}
	bg := context.Background()
	r1 := mustAcquire(t, f, bg, false)
	got := make(chan func())
	go func() { got <- mustAcquire(t, f, bg, true) }()
	waitFor(t, func() bool { return queued(f, "h") == 1 })
	shared := make(chan func())
	go func() { shared <- mustAcquire(t, f, bg, false) }()
	waitFor(t, func() bool { return queued(f, "h") == 2 })
	select {
	case <-got:
		t.Fatal("exclusive started while a call was in flight")
	case <-shared:
		t.Fatal("shared call passed the queued exclusive call")
	case <-time.After(20 * time.Millisecond):
	}
	r1()
	rx := <-got
	select {
	case <-shared:
		t.Fatal("shared call started during the exclusive call")
	case <-time.After(20 * time.Millisecond):
	}
	rx()
	(<-shared)()
}

func TestGateFIFOWithoutStarvation(t *testing.T) {
	f := &Fleet{}
	bg := context.Background()
	r1 := mustAcquire(t, f, bg, false)
	r2 := mustAcquire(t, f, bg, false)
	var mu sync.Mutex
	var order []string
	var wg sync.WaitGroup
	for i, c := range []struct {
		name string
		excl bool
	}{{"excl", true}, {"late1", false}, {"late2", false}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel := mustAcquire(t, f, bg, c.excl)
			mu.Lock()
			order = append(order, c.name)
			mu.Unlock()
			rel()
		}()
		waitFor(t, func() bool { return queued(f, "h") == i+1 })
	}
	r1()
	r2()
	wg.Wait()
	if order[0] != "excl" {
		t.Errorf("order = %v, the exclusive call was starved", order)
	}
}

func TestGateNoDeadlockMixed(t *testing.T) {
	f := &Fleet{}
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					rel := mustAcquire(t, f, context.Background(), (i+j)%5 == 0)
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
	f := &Fleet{}
	bg := context.Background()
	r1 := mustAcquire(t, f, bg, false)
	r2 := mustAcquire(t, f, bg, false)
	ctx, cancel := context.WithTimeout(bg, 20*time.Millisecond)
	defer cancel()
	if _, err := f.acquire(ctx, "h", false); err != context.DeadlineExceeded {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if queued(f, "h") != 0 {
		t.Error("expired waiter is still queued")
	}
	r1()
	r3 := mustAcquire(t, f, bg, false)
	r2()
	r3()
	if gateCount(f) != 0 {
		t.Error("slot leaked")
	}
}

func TestGateCancelledExclusiveHeadUnblocksFollowers(t *testing.T) {
	f := &Fleet{}
	bg := context.Background()
	r1 := mustAcquire(t, f, bg, false)
	ctx, cancel := context.WithCancel(bg)
	errc := make(chan error, 1)
	go func() { _, err := f.acquire(ctx, "h", true); errc <- err }()
	waitFor(t, func() bool { return queued(f, "h") == 1 })
	follower := make(chan func())
	go func() { follower <- mustAcquire(t, f, bg, false) }()
	waitFor(t, func() bool { return queued(f, "h") == 2 })
	cancel()
	if err := <-errc; err != context.Canceled {
		t.Fatalf("err = %v", err)
	}
	select {
	case rel := <-follower:
		rel()
	case <-time.After(5 * time.Second):
		t.Fatal("follower stayed blocked behind a cancelled exclusive call")
	}
	r1()
}

func TestExpiredRequestSendsNothing(t *testing.T) {
	c := testClient(t)
	hold, err := c.fleet.acquire(context.Background(), c.host, true)
	if err != nil {
		t.Fatal(err)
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
	hold()
	if _, err := c.Rows(context.Background(), "system/resource"); err != nil {
		t.Fatal(err)
	}
}
