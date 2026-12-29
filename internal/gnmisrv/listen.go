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

// listenChanges makes ON_CHANGE push-driven where RouterOS can push. It opens
// one api-ssl session for the stream and runs "listen" on every menu the
// ON_CHANGE subscriptions read. A change marks the subscriptions that read the
// menu (sc.kick) and wakes the stream loop, which then samples them over REST
// and sends what differs, as a poll would, only sooner.
//
// Menus without listen (singletons such as system/identity) and values that
// change without a record change (counters) are not pushed: those still come
// from the OnChangeInterval polling, which keeps running for every ON_CHANGE
// subscription. Any failure here only means the stream stays polled.
func (s *Server) listenChanges(ctx context.Context, ros model.Device, target string, subs []*subscription, wake chan<- struct{}) {
	a, ok := ros.(apiDevice)
	if !ok {
		return
	}
	byMenu := map[string][]*subscription{}
	for _, sc := range subs {
		if !sc.onChange {
			continue
		}
		for _, r := range s.model.Resources(sc.paths, pb.GetRequest_ALL) {
			byMenu[r] = append(byMenu[r], sc)
		}
	}
	if len(byMenu) == 0 {
		return
	}
	conn, err := a.API(ctx)
	if err != nil {
		if !errors.Is(err, routeros.ErrNoAPI) && ctx.Err() == nil {
			log.Printf("listen %s: %v; on_change stays polled", target, err)
		}
		return
	}
	context.AfterFunc(ctx, func() { conn.Close() })
	menus := make([]string, 0, len(byMenu))
	for m := range byMenu {
		menus = append(menus, m)
	}
	sort.Strings(menus)
	log.Printf("listen %s: starting on %s", target, strings.Join(menus, " "))
	for _, menu := range menus {
		scs := byMenu[menu]
		go func() {
			err := conn.Listen(ctx, menu, func(rosapi.Reply) {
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
			})
			if err == nil || ctx.Err() != nil {
				return
			}
			var re *rosapi.Error
			if errors.As(err, &re) {
				// No listen in this menu (singletons): it stays polled.
				log.Printf("listen %s %s: not pushed (%s); polled every %s", target, menu, re.Message, s.OnChangeInterval)
				return
			}
			log.Printf("listen %s %s: %v; on_change stays polled", target, menu, err)
		}()
	}
}
