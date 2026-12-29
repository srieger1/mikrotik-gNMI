package gnmisrv

import (
	"context"
	"testing"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"

	"github.com/n4tash4/mikrotik-gNMI/internal/model"
	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi/rosapitest"
)

// startAPI runs a fake api-ssl service for switch1 and points the fleet at it.
func startAPI(t *testing.T, e env, noListen ...string) *rosapitest.Server {
	t.Helper()
	api := &rosapitest.Server{Pass: "pw", NoListen: map[string]bool{}}
	for _, m := range noListen {
		api.NoListen[m] = true
	}
	e.server.Fleet().APIPort = rosapitest.Start(t, api, &e.cert)
	return api
}

func TestSubscribeOnChangeIsPushedByListen(t *testing.T) {
	e := start(t, "127.0.0.0/8")
	e.server.OnChangeInterval = time.Hour // only a push can bring the change
	api := startAPI(t, e)
	e.dev.set("interface", ifaceRows("true", "ether1"))
	ctx, cancel := context.WithCancel(as("alice", "pw"))
	defer cancel()
	ch := feed(subscribe(t, e, ctx, statusSub("ether1", &pb.Subscription{Mode: pb.SubscriptionMode_ON_CHANGE})))
	if u := next(t, ch).GetUpdate().GetUpdate(); len(u) != 1 || u[0].Val.GetStringVal() != "UP" {
		t.Fatalf("initial: %v", u)
	}
	if !next(t, ch).GetSyncResponse() {
		t.Fatal("want sync_response after the initial values")
	}
	api.WaitListening(t, "interface", 1)

	e.dev.set("interface", ifaceRows("false", "ether1"))
	api.Push("interface", ".id=*1", "name=ether1", "running=false")
	if u := next(t, ch).GetUpdate().GetUpdate(); len(u) != 1 || u[0].Val.GetStringVal() != "DOWN" {
		t.Fatalf("change: %v", u)
	}

	// A push that changes nothing the subscription reads sends nothing.
	api.Push("interface", ".id=*1", "name=ether1", "comment=x")
	quiet(t, ch, 200*time.Millisecond)

	e.dev.set("interface", ifaceRows("false"))
	api.Push("interface", ".dead=true", ".id=*1")
	n := next(t, ch).GetUpdate()
	if len(n.GetDelete()) != 1 || model.PathString(n.GetDelete()[0]) != "/interfaces/interface[name=ether1]/state/oper-status" {
		t.Fatalf("delete: %v", n)
	}

	cancel()
	api.WaitListening(t, "interface", 0)
}

func TestSubscribeOnChangeBurstIsOneSample(t *testing.T) {
	e := start(t, "127.0.0.0/8")
	e.server.OnChangeInterval = time.Hour
	api := startAPI(t, e)
	e.dev.set("interface", ifaceRows("true", "ether1"))
	ctx, cancel := context.WithCancel(as("alice", "pw"))
	defer cancel()
	ch := feed(subscribe(t, e, ctx, statusSub("ether1", &pb.Subscription{Mode: pb.SubscriptionMode_ON_CHANGE})))
	next(t, ch)
	next(t, ch)
	api.WaitListening(t, "interface", 1)

	e.dev.mu.Lock()
	before := len(e.dev.rawPaths)
	e.dev.mu.Unlock()
	e.dev.set("interface", ifaceRows("false", "ether1"))
	for range 5 {
		api.Push("interface", ".id=*1", "name=ether1")
	}
	next(t, ch)
	quiet(t, ch, 200*time.Millisecond)
	e.dev.mu.Lock()
	reads := len(e.dev.rawPaths) - before
	e.dev.mu.Unlock()
	if reads > 3 {
		t.Fatalf("a burst of 5 pushes made %d REST reads; want one sample", reads)
	}
}

func TestSubscribeOnChangeWithoutListenStaysPolled(t *testing.T) {
	e := start(t, "127.0.0.0/8")
	e.server.OnChangeInterval = 30 * time.Millisecond
	// The device has an api service, but no menu can listen.
	startAPI(t, e, "interface", "interface/bonding", "interface/vlan", "ip/address", "ipv6/address", "system/clock")
	e.dev.set("interface", ifaceRows("true", "ether1"))
	ctx, cancel := context.WithCancel(as("alice", "pw"))
	defer cancel()
	ch := feed(subscribe(t, e, ctx, statusSub("ether1", &pb.Subscription{Mode: pb.SubscriptionMode_ON_CHANGE})))
	next(t, ch)
	next(t, ch)
	e.dev.set("interface", ifaceRows("false", "ether1"))
	if u := next(t, ch).GetUpdate().GetUpdate(); len(u) != 1 || u[0].Val.GetStringVal() != "DOWN" {
		t.Fatalf("change: %v", u)
	}
}

func TestSubscribeOnChangeAPIDownStaysPolled(t *testing.T) {
	e := start(t, "127.0.0.0/8")
	e.server.OnChangeInterval = 30 * time.Millisecond
	e.server.Fleet().APIPort = "1" // nothing listens there
	e.dev.set("interface", ifaceRows("true", "ether1"))
	ctx, cancel := context.WithCancel(as("alice", "pw"))
	defer cancel()
	ch := feed(subscribe(t, e, ctx, statusSub("ether1", &pb.Subscription{Mode: pb.SubscriptionMode_ON_CHANGE})))
	next(t, ch)
	next(t, ch)
	e.dev.set("interface", ifaceRows("false", "ether1"))
	if u := next(t, ch).GetUpdate().GetUpdate(); len(u) != 1 || u[0].Val.GetStringVal() != "DOWN" {
		t.Fatalf("change: %v", u)
	}
}
