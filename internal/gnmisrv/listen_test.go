package gnmisrv

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/n4tash4/mikrotik-gNMI/internal/model"
	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi"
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

func restReads(e env, res string) int {
	e.dev.mu.Lock()
	defer e.dev.mu.Unlock()
	n := 0
	for _, p := range e.dev.rawPaths {
		if p == "/rest/"+res {
			n++
		}
	}
	return n
}

func octetsSub(every time.Duration) *pb.SubscriptionList {
	return &pb.SubscriptionList{Prefix: host("switch1"), Mode: pb.SubscriptionList_STREAM, Encoding: pb.Encoding_PROTO,
		Subscription: []*pb.Subscription{{Path: p("interfaces", "interface[name=ether1]", "state", "counters", "in-octets"),
			Mode: pb.SubscriptionMode_SAMPLE, SampleInterval: uint64(every)}}}
}

func etherRow(rx string) []string {
	return []string{".id=*1", "name=ether1", "type=ether", "running=true", "disabled=false", "rx-byte=" + rx}
}

// waitValue reads updates until one carries want.
func waitValue(t *testing.T, ch chan *pb.SubscribeResponse, want uint64) {
	t.Helper()
	for {
		for _, u := range next(t, ch).GetUpdate().GetUpdate() {
			if u.GetVal().GetUintVal() == want {
				return
			}
		}
	}
}

func TestSubscribeSampleReadsTheLiveTableBelowTheRESTMinimum(t *testing.T) {
	e := start(t, "127.0.0.0/8")
	e.server.MinSampleInterval = time.Hour // over REST, 30ms would be refused
	e.server.MinLiveSampleInterval = 10 * time.Millisecond
	e.server.LiveSampleInterval = 10 * time.Millisecond
	api := startAPI(t, e)
	ctx, cancel := context.WithCancel(as("alice", "pw"))
	defer cancel()
	ch := feed(subscribe(t, e, ctx, octetsSub(30*time.Millisecond)))
	api.WaitListening(t, "print:interface", 1)
	api.Section("interface", etherRow("100"))

	waitValue(t, ch, 100)
	api.Section("interface", etherRow("200"))
	waitValue(t, ch, 200)
	if n := restReads(e, "interface"); n != 0 {
		t.Fatalf("%d REST reads of interface; want all from the live table", n)
	}
	cancel()
	api.WaitListening(t, "print:interface", 0)
}

func TestSubscribeSampleBelowTheRESTMinimumNeedsTheAPI(t *testing.T) {
	e := start(t, "127.0.0.0/8")
	e.server.MinSampleInterval = time.Hour
	e.server.MinLiveSampleInterval = 10 * time.Millisecond
	st := subscribe(t, e, as("alice", "pw"), octetsSub(30*time.Millisecond))
	if _, err := st.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("got %v, want InvalidArgument without an API port", err)
	}
}

func TestSubscribeOnChangeSingletonIsPrinted(t *testing.T) {
	e := start(t, "127.0.0.0/8")
	e.server.OnChangeInterval = time.Hour
	e.server.LiveOnChangeInterval = 10 * time.Millisecond
	api := startAPI(t, e, "system/identity") // no listen, as on RouterOS
	ctx, cancel := context.WithCancel(as("alice", "pw"))
	defer cancel()
	ch := feed(subscribe(t, e, ctx, &pb.SubscriptionList{Prefix: host("switch1"), Mode: pb.SubscriptionList_STREAM, Encoding: pb.Encoding_PROTO,
		Subscription: []*pb.Subscription{{Path: hostname(), Mode: pb.SubscriptionMode_ON_CHANGE}}}))
	if u := next(t, ch).GetUpdate().GetUpdate(); len(u) != 1 || u[0].Val.GetStringVal() != "router-a" {
		t.Fatalf("initial: %v", u)
	}
	next(t, ch) // sync
	api.WaitListening(t, "print:system/identity", 1)
	api.Section("system/identity", []string{"name=router-a"})
	api.Section("system/identity", []string{"name=router-a"})
	quiet(t, ch, 100*time.Millisecond)
	api.Section("system/identity", []string{"name=router-b"})
	if u := next(t, ch).GetUpdate().GetUpdate(); len(u) != 1 || u[0].Val.GetStringVal() != "router-b" {
		t.Fatalf("change: %v", u)
	}
}

func TestLiveTableTakesEmptyAndMultiRowSections(t *testing.T) {
	tb := newLiveTable("interface")
	var changes atomic.Int32
	tb.onCommit(func(changed bool) {
		if changed {
			changes.Add(1)
		}
	})
	tb.add(rosapi.Reply{Type: "!re", Attrs: map[string]string{".section": "0", "name": "ether1"}})
	tb.add(rosapi.Reply{Type: "!re", Attrs: map[string]string{".section": "0", "name": "ether2"}})
	if _, ok := tb.Rows(); ok {
		t.Fatal("a section is not complete before the next one or the pause")
	}
	tb.add(rosapi.Reply{Type: "!re", Attrs: map[string]string{".section": "1", "name": "ether1"}})
	rows, ok := tb.Rows()
	if !ok || len(rows) != 2 || rows[1]["name"] != "ether2" || rows[0][".section"] != nil {
		t.Fatalf("section 0: %v %v", rows, ok)
	}
	time.Sleep(3 * sectionQuiet)
	if rows, _ := tb.Rows(); len(rows) != 1 || changes.Load() != 1 {
		t.Fatalf("section 1 after the pause: %v, %d changes", rows, changes.Load())
	}
	tb.add(rosapi.Reply{Type: "!empty"})
	if rows, ok := tb.Rows(); !ok || len(rows) != 0 || changes.Load() != 2 {
		t.Fatalf("empty: %v %v, %d changes", rows, ok, changes.Load())
	}
	tb.stop()
	if _, ok := tb.Rows(); ok {
		t.Fatal("a stopped table must not be read")
	}
}

func TestSubscribeOnChangeSilentListenIsPrinted(t *testing.T) {
	silentListen["system/identity"] = true
	defer delete(silentListen, "system/identity")
	e := start(t, "127.0.0.0/8")
	e.server.OnChangeInterval = time.Hour
	e.server.LiveOnChangeInterval = 10 * time.Millisecond
	api := startAPI(t, e) // the fake device would accept listen here
	ctx, cancel := context.WithCancel(as("alice", "pw"))
	defer cancel()
	ch := feed(subscribe(t, e, ctx, &pb.SubscriptionList{Prefix: host("switch1"), Mode: pb.SubscriptionList_STREAM, Encoding: pb.Encoding_PROTO,
		Subscription: []*pb.Subscription{{Path: hostname(), Mode: pb.SubscriptionMode_ON_CHANGE}}}))
	api.WaitListening(t, "print:system/identity", 1)
	api.Section("system/identity", []string{"name=router-a"})
	if u := next(t, ch).GetUpdate().GetUpdate(); len(u) != 1 || u[0].Val.GetStringVal() != "router-a" {
		t.Fatalf("initial: %v", u)
	}
	next(t, ch) // sync
	if n := api.Listening("system/identity"); n != 0 {
		t.Fatalf("%d listens on a silent menu; want it printed only", n)
	}
	api.Section("system/identity", []string{"name=router-b"})
	if u := next(t, ch).GetUpdate().GetUpdate(); len(u) != 1 || u[0].Val.GetStringVal() != "router-b" {
		t.Fatalf("change: %v", u)
	}
}
