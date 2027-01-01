package gnmisrv

import (
	"context"
	"errors"
	"log"
	"sort"
	"strings"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"

	"github.com/n4tash4/mikrotik-gNMI/internal/model"
	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi"
	"github.com/n4tash4/mikrotik-gNMI/internal/routeros"
)

// listenDebounce is how long an ON_CHANGE subscription waits after a pushed
// change before it samples, so one console command that touches several
// menus (an address, its connected route, the interface) is one sample.
const listenDebounce = 50 * time.Millisecond

// liveReadyTimeout bounds how long a stream waits for its live tables before
// the initial sample; a table that is not ready is read over REST.
const liveReadyTimeout = 2 * time.Second

// apiDevice is a device that can open an api-ssl session.
type apiDevice interface {
	API(ctx context.Context) (*rosapi.Conn, error)
}

func (d *cachedDevice) API(ctx context.Context) (*rosapi.Conn, error) {
	if a, ok := d.Device.(apiDevice); ok {
		return a.API(ctx)
	}
	return nil, routeros.ErrNoAPI
}

// kick marks the subscriptions as changed and wakes the stream loop.
func kick(scs []*subscription, wake chan<- struct{}) {
	for _, sc := range scs {
		select {
		case sc.kick <- struct{}{}:
		default:
		}
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

// push sets up what the RouterOS API can do for a stream, on one api-ssl
// session opened as the caller, and returns the device the stream samples:
//
//   - SAMPLE: every menu the subscription reads gets a live table
//     ("<menu>/print =interval="), so a sample reads no REST and an interval
//     below MinSampleInterval is possible (down to MinLiveSampleInterval).
//   - ON_CHANGE: every menu runs "<menu>/listen"; a change samples the
//     subscriptions that read it right away. Menus without listen
//     (singletons such as system/identity) and menus whose listen sends
//     nothing (silentListen) get a live table at LiveOnChangeInterval
//     instead, and a section that differs from the one before counts as a
//     change.
//
// Values that change without a record change (counters) are not pushed by
// listen: ON_CHANGE still polls every OnChangeInterval as the fallback for
// those and for a lost session. If the API is off or unreachable, push
// returns ros as it is and the stream works over REST as before.
func (s *Server) push(ctx context.Context, ros model.Device, target string, subs []*subscription, wake chan<- struct{}) model.Device {
	a, ok := ros.(apiDevice)
	if !ok {
		return ros
	}
	onChange := map[string][]*subscription{}
	sample := map[string]time.Duration{}
	for _, sc := range subs {
		sc.resources = s.model.Resources(sc.paths, pb.GetRequest_ALL)
		for _, r := range sc.resources {
			if sc.onChange {
				onChange[r] = append(onChange[r], sc)
				continue
			}
			if sc.every <= 0 {
				continue // ONCE and POLL
			}
			every := min(sc.every, s.LiveSampleInterval)
			if cur, ok := sample[r]; !ok || every < cur {
				sample[r] = every
			}
		}
	}
	if len(onChange) == 0 && len(sample) == 0 {
		return ros
	}
	conn, err := a.API(ctx)
	if err != nil {
		if !errors.Is(err, routeros.ErrNoAPI) && ctx.Err() == nil {
			log.Printf("push %s: %v; the stream reads over REST", target, err)
		}
		return ros
	}
	context.AfterFunc(ctx, func() { conn.Close() })
	ld := &liveDevice{Device: ros, conn: conn, target: target, tables: map[string]*liveTable{}}

	for _, r := range sortedKeys(sample) {
		ld.table(ctx, r, sample[r])
	}
	if len(sample) > 0 {
		log.Printf("live %s: %s", target, strings.Join(sortedKeys(sample), " "))
	}

	if len(onChange) > 0 {
		log.Printf("listen %s: starting on %s", target, strings.Join(sortedKeys(onChange), " "))
	}
	for _, menu := range sortedKeys(onChange) {
		scs := onChange[menu]
		// Print the menu every LiveOnChangeInterval and compare, for menus
		// without a working listen.
		printed := func(why string) {
			log.Printf("listen %s %s: not pushed (%s); printed every %s instead", target, menu, why, s.LiveOnChangeInterval)
			ld.table(ctx, menu, s.LiveOnChangeInterval).onCommit(func(changed bool) {
				if changed {
					kick(scs, wake)
				}
			})
		}
		if silentListen[menu] {
			printed("listen sends no events here")
			continue
		}
		go func() {
			err := conn.Listen(ctx, menu, func(rosapi.Reply) { kick(scs, wake) })
			if err == nil || ctx.Err() != nil {
				return
			}
			var re *rosapi.Error
			if !errors.As(err, &re) {
				log.Printf("listen %s %s: %v; polled every %s", target, menu, err, s.OnChangeInterval)
				return
			}
			printed(re.Message) // no listen in this menu (singletons)
		}()
	}
	ld.wait(ctx, liveReadyTimeout)
	return ld
}

// silentListen lists the menus where RouterOS accepts "listen" but sends
// nothing, even when a record appears, changes or goes away (seen on 7.24:
// a BGP session that goes down and comes back). They are printed instead.
var silentListen = map[string]bool{
	"routing/bgp/connection": true,
	"routing/bgp/session":    true,
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
