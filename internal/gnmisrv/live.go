package gnmisrv

import (
	"context"
	"fmt"
	"log"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/n4tash4/mikrotik-gNMI/internal/model"
	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi"
)

// sectionQuiet is how long a live table waits after the last record of a
// print section before it takes the section as complete. RouterOS sends a
// section's records back to back, so a short pause marks its end.
const sectionQuiet = 20 * time.Millisecond

// liveTable is a copy of one RouterOS menu kept current by
// "<menu>/print =interval=...": RouterOS prints the whole menu again every
// interval, each time as a new ".section", and "!empty" for an empty menu.
// The records are the same as REST returns, so the model reads them as it
// reads REST rows.
type liveTable struct {
	res string

	mu      sync.Mutex
	rows    []model.Row // the last complete section
	ok      bool        // rows is set and the stream is running
	cur     []model.Row // the section being received
	curSec  string
	quiet   *time.Timer
	hooks   []func(changed bool)
	ready   chan struct{} // closed at the first complete section or when the stream ends
	readyed bool
}

func newLiveTable(res string) *liveTable {
	return &liveTable{res: res, ready: make(chan struct{})}
}

// onCommit adds fn, called after each complete section with whether the
// records differ from the section before. The first section is not a change.
func (t *liveTable) onCommit(fn func(changed bool)) {
	t.mu.Lock()
	t.hooks = append(t.hooks, fn)
	t.mu.Unlock()
}

// Rows returns the last complete section, and false while there is none or
// after the stream ended.
func (t *liveTable) Rows() ([]model.Row, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rows, t.ok
}

func (t *liveTable) markReady() {
	if !t.readyed {
		t.readyed = true
		close(t.ready)
	}
}

// add takes one reply of the print stream.
func (t *liveTable) add(r rosapi.Reply) {
	t.mu.Lock()
	if r.Type == "!empty" {
		t.cur, t.curSec = []model.Row{}, ""
		fire := t.commitLocked()
		t.mu.Unlock()
		fire()
		return
	}
	sec := r.Attrs[".section"]
	var fire func()
	if t.cur != nil && sec != t.curSec {
		fire = t.commitLocked()
	}
	row := make(model.Row, len(r.Attrs))
	for k, v := range r.Attrs {
		if k != ".section" {
			row[k] = v
		}
	}
	t.curSec = sec
	t.cur = append(t.cur, row)
	if t.quiet != nil {
		t.quiet.Stop()
	}
	t.quiet = time.AfterFunc(sectionQuiet, t.commit)
	t.mu.Unlock()
	if fire != nil {
		fire()
	}
}

func (t *liveTable) commit() {
	t.mu.Lock()
	fire := t.commitLocked()
	t.mu.Unlock()
	fire()
}

// commitLocked makes the section being received the current one. It returns
// the hook calls, to make after the lock is released.
func (t *liveTable) commitLocked() func() {
	if t.cur == nil {
		return func() {}
	}
	if t.quiet != nil {
		t.quiet.Stop()
		t.quiet = nil
	}
	first := !t.ok && !t.readyed
	changed := !first && !reflect.DeepEqual(t.rows, t.cur)
	t.rows, t.cur, t.ok = t.cur, nil, true
	t.markReady()
	hooks := append([]func(bool){}, t.hooks...)
	return func() {
		for _, h := range hooks {
			h(changed)
		}
	}
}

// stop marks the table unusable, so reads go to REST again.
func (t *liveTable) stop() {
	t.mu.Lock()
	t.ok = false
	if t.quiet != nil {
		t.quiet.Stop()
	}
	t.markReady()
	t.mu.Unlock()
}

// liveDevice reads the menus it has a live table for from that table, and
// every other one, or one whose table is not usable, over REST.
type liveDevice struct {
	model.Device
	conn   *rosapi.Conn
	target string

	mu     sync.Mutex
	tables map[string]*liveTable
}

func (d *liveDevice) Rows(ctx context.Context, resource string) ([]model.Row, error) {
	d.mu.Lock()
	t := d.tables[resource]
	d.mu.Unlock()
	if t != nil {
		if rows, ok := t.Rows(); ok {
			return rows, nil
		}
	}
	return d.Device.Rows(ctx, resource)
}

// table returns the live table of res, starting "<res>/print =interval=every"
// for it the first time. A table that runs already is shared, whatever its
// interval.
func (d *liveDevice) table(ctx context.Context, res string, every time.Duration) *liveTable {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, ok := d.tables[res]; ok {
		return t
	}
	t := newLiveTable(res)
	d.tables[res] = t
	go func() {
		defer t.stop()
		err := d.conn.Stream(ctx, t.add, "/"+strings.Trim(res, "/")+"/print", "=interval="+rosDuration(every))
		if err != nil && ctx.Err() == nil {
			log.Printf("live %s %s: %v; read over REST", d.target, res, err)
		}
	}()
	return t
}

// usable reports whether every resource has a live table with records.
func (d *liveDevice) usable(resources []string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range resources {
		t := d.tables[r]
		if t == nil {
			return false
		}
		if _, ok := t.Rows(); !ok {
			return false
		}
	}
	return true
}

// wait waits until every table has its first section or has failed, or until
// ctx ends or the timeout passes.
func (d *liveDevice) wait(ctx context.Context, timeout time.Duration) {
	d.mu.Lock()
	tables := make([]*liveTable, 0, len(d.tables))
	for _, t := range d.tables {
		tables = append(tables, t)
	}
	d.mu.Unlock()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for _, t := range tables {
		select {
		case <-t.ready:
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		}
	}
}

// rosDuration writes d the way RouterOS reads an interval: "2s", "500ms".
func rosDuration(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", d/time.Second)
	}
	return fmt.Sprintf("%dms", d.Milliseconds())
}
