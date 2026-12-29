// Command gnmi-bench measures how fast a gNMI agent reports RouterOS changes,
// and how much REST it costs. It changes the device itself, over the RouterOS
// API, and timestamps each change and each gNMI update on the same clock.
//
// Scenarios:
//
//	mtu       ON_CHANGE on /interfaces/interface[name=<bridge>]/config/mtu;
//	          sets a unique MTU (1280+i) on a bridge it creates.
//	hostname  ON_CHANGE on /system/config/hostname; sets "bench-<i>".
//	listen-raw like mtu, but without the agent: a second API session runs
//	          /interface/listen, and the update is its "!re". This is the share
//	          of the latency that RouterOS itself adds.
//	sample    SAMPLE on /interfaces/interface[name=<iface>]/state/counters/in-octets
//	          for -duration; reports the intervals between updates.
//
// For mtu and hostname, every change has its own value, so each update maps
// to one change: latency is the update's arrival minus the moment the device
// confirmed the change ("!done"). A change whose value never arrives is
// "missed" (overwritten before the agent looked).
//
// One line per change (or update) goes to -csv, and one summary line to
// -summary (TSV, appended). The RouterOS and gNMI passwords are read from
// ROS_PASSWORD and GNMI_PASSWORD.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/csv"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"

	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi"
)

type config struct {
	gnmiAddr, target, user, ca string
	apiAddr, apiUser           string
	metrics                    string
	scenario, label            string
	n                          int
	gapMin, gapMax, timeout    time.Duration
	sampleInterval, duration   time.Duration
	bridge, iface              string
	csvPath, summaryPath       string
}

func main() {
	var c config
	flag.StringVar(&c.gnmiAddr, "gnmi", "localhost:9339", "gNMI agent host:port")
	flag.StringVar(&c.target, "target", "", "gNMI target (device name)")
	flag.StringVar(&c.user, "user", "", "user for gNMI and the RouterOS API")
	flag.StringVar(&c.ca, "ca", "", "PEM CA for the agent and the device certificates")
	flag.StringVar(&c.apiAddr, "api", "", "device api-ssl host:port, for making the changes")
	flag.StringVar(&c.metrics, "metrics", "", "agent metrics URL, e.g. http://localhost:9340/metrics (optional)")
	flag.StringVar(&c.scenario, "scenario", "mtu", "mtu, hostname or sample")
	flag.StringVar(&c.label, "label", "", "name of the agent setup in the output, e.g. api or rest")
	flag.IntVar(&c.n, "n", 50, "changes to make (mtu, hostname)")
	flag.DurationVar(&c.gapMin, "gap-min", time.Second, "shortest pause between changes")
	flag.DurationVar(&c.gapMax, "gap-max", 2*time.Second, "longest pause between changes (uniform in between)")
	flag.DurationVar(&c.timeout, "timeout", 15*time.Second, "how long to wait for the last change to arrive")
	flag.DurationVar(&c.sampleInterval, "sample-interval", time.Second, "sample_interval (sample)")
	flag.DurationVar(&c.duration, "duration", time.Minute, "how long to subscribe (sample)")
	flag.StringVar(&c.bridge, "bridge", "bench0", "bridge the mtu scenario creates and removes")
	flag.StringVar(&c.iface, "iface", "ether1", "interface the sample scenario reads")
	flag.StringVar(&c.csvPath, "csv", "", "per-change CSV output file")
	flag.StringVar(&c.summaryPath, "summary", "", "TSV file the summary line is appended to")
	flag.Parse()
	if c.target == "" || c.user == "" || (c.scenario != "sample" && c.apiAddr == "") {
		flag.Usage()
		os.Exit(2)
	}
	if c.label == "" {
		c.label = c.gnmiAddr
	}
	ctx := context.Background()
	var err error
	switch c.scenario {
	case "mtu", "hostname", "listen-raw":
		err = runChanges(ctx, c)
	case "sample":
		err = runSample(ctx, c)
	default:
		err = fmt.Errorf("unknown scenario %q", c.scenario)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func roots(path string) (*x509.CertPool, error) {
	if path == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("no certificates in %s", path)
	}
	return p, nil
}

func dialAPI(ctx context.Context, c config) (*rosapi.Conn, error) {
	pool, err := roots(c.ca)
	if err != nil {
		return nil, err
	}
	host, _, _ := net.SplitHostPort(c.apiAddr)
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", c.apiAddr)
	if err != nil {
		return nil, err
	}
	tc := tls.Client(raw, &tls.Config{RootCAs: pool, ServerName: host, MinVersion: tls.VersionTLS12})
	return rosapi.New(ctx, tc, c.user, os.Getenv("ROS_PASSWORD"))
}

// arrival is one leaf value as it arrived.
type arrival struct {
	at    time.Time
	path  string
	value string
}

// subscribe opens the gNMI stream and sends every update to the returned
// channel. It returns after the sync_response.
func subscribe(ctx context.Context, c config, list *pb.SubscriptionList) (<-chan arrival, func(), error) {
	pool, err := roots(c.ca)
	if err != nil {
		return nil, nil, err
	}
	conn, err := grpc.NewClient(c.gnmiAddr, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})))
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(ctx, "username", c.user, "password", os.Getenv("GNMI_PASSWORD")))
	stop := func() { cancel(); conn.Close() }
	st, err := pb.NewGNMIClient(conn).Subscribe(ctx)
	if err != nil {
		stop()
		return nil, nil, err
	}
	if err := st.Send(&pb.SubscribeRequest{Request: &pb.SubscribeRequest_Subscribe{Subscribe: list}}); err != nil {
		stop()
		return nil, nil, err
	}
	out := make(chan arrival, 4096)
	synced := make(chan error, 1)
	go func() {
		defer close(out)
		once := sync.Once{}
		for {
			r, err := st.Recv()
			now := time.Now()
			if err != nil {
				once.Do(func() { synced <- err })
				return
			}
			if r.GetSyncResponse() {
				once.Do(func() { synced <- nil })
				continue
			}
			for _, u := range r.GetUpdate().GetUpdate() {
				out <- arrival{at: now, path: pathString(u.GetPath()), value: valueString(u.GetVal())}
			}
		}
	}()
	select {
	case err := <-synced:
		if err != nil {
			stop()
			return nil, nil, err
		}
	case <-time.After(30 * time.Second):
		stop()
		return nil, nil, fmt.Errorf("no sync_response within 30s")
	}
	return out, stop, nil
}

func pathString(p *pb.Path) string {
	var b strings.Builder
	for _, e := range p.GetElem() {
		b.WriteString("/" + e.GetName())
	}
	return b.String()
}

func valueString(v *pb.TypedValue) string {
	switch x := v.GetValue().(type) {
	case *pb.TypedValue_StringVal:
		return x.StringVal
	case *pb.TypedValue_UintVal:
		return strconv.FormatUint(x.UintVal, 10)
	case *pb.TypedValue_IntVal:
		return strconv.FormatInt(x.IntVal, 10)
	case *pb.TypedValue_BoolVal:
		return strconv.FormatBool(x.BoolVal)
	}
	return v.String()
}

func elem(name string, keys ...string) *pb.PathElem {
	e := &pb.PathElem{Name: name}
	if len(keys) == 2 {
		e.Key = map[string]string{keys[0]: keys[1]}
	}
	return e
}

// restRequests sums the agent's REST request counter for the target.
func restRequests(url, target string) (float64, error) {
	if url == "" {
		return math.NaN(), nil
	}
	resp, err := http.Get(url)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	var sum float64
	for _, l := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(l, "mikrotik_gnmi_rest_requests_total{") || !strings.Contains(l, `target="`+target+`"`) {
			continue
		}
		f := strings.Fields(l)
		v, err := strconv.ParseFloat(f[len(f)-1], 64)
		if err == nil {
			sum += v
		}
	}
	return sum, nil
}

type change struct {
	i          int
	value      string
	sent, done time.Time
	arrived    time.Time
	seen       bool
	latency    time.Duration
	sinceSent  time.Duration
}

func runChanges(ctx context.Context, c config) error {
	api, err := dialAPI(ctx, c)
	if err != nil {
		return fmt.Errorf("api: %w", err)
	}
	defer api.Close()

	var path *pb.Path
	var set func(v string) []string
	var value func(i int) string
	var cleanup func()
	switch c.scenario {
	case "mtu", "listen-raw":
		api.Run(ctx, "/interface/bridge/remove", "=numbers="+c.bridge) //nolint:errcheck // may not exist
		if _, err := api.Run(ctx, "/interface/bridge/add", "=name="+c.bridge, "=mtu=1279"); err != nil {
			return fmt.Errorf("create %s: %w", c.bridge, err)
		}
		cleanup = func() { api.Run(context.Background(), "/interface/bridge/remove", "=numbers="+c.bridge) } //nolint:errcheck
		path = &pb.Path{Elem: []*pb.PathElem{elem("interfaces"), elem("interface", "name", c.bridge), elem("config"), elem("mtu")}}
		set = func(v string) []string { return []string{"/interface/set", "=numbers=" + c.bridge, "=mtu=" + v} }
		value = func(i int) string { return strconv.Itoa(1280 + i) }
	case "hostname":
		old, err := api.Run(ctx, "/system/identity/print")
		if err != nil || len(old) == 0 {
			return fmt.Errorf("read identity: %v", err)
		}
		name := old[0].Attrs["name"]
		cleanup = func() { api.Run(context.Background(), "/system/identity/set", "=name="+name) } //nolint:errcheck
		path = &pb.Path{Elem: []*pb.PathElem{elem("system"), elem("config"), elem("hostname")}}
		set = func(v string) []string { return []string{"/system/identity/set", "=name=" + v} }
		value = func(i int) string { return fmt.Sprintf("bench-%d", i) }
	}
	defer cleanup()
	time.Sleep(time.Second) // let the agent see the start value before subscribing

	var arrivals <-chan arrival
	if c.scenario == "listen-raw" {
		if arrivals, err = rawListen(ctx, c); err != nil {
			return fmt.Errorf("listen: %w", err)
		}
	} else {
		list := &pb.SubscriptionList{Prefix: &pb.Path{Target: c.target}, Mode: pb.SubscriptionList_STREAM, Encoding: pb.Encoding_PROTO,
			Subscription: []*pb.Subscription{{Path: path, Mode: pb.SubscriptionMode_ON_CHANGE}}}
		var stop func()
		if arrivals, stop, err = subscribe(ctx, c, list); err != nil {
			return fmt.Errorf("subscribe: %w", err)
		}
		defer stop()
	}

	var mu sync.Mutex
	first := map[string]time.Time{}
	go func() {
		for a := range arrivals {
			mu.Lock()
			if _, ok := first[a.value]; !ok {
				first[a.value] = a.at
			}
			mu.Unlock()
		}
	}()

	rest0, err := restRequests(c.metrics, c.target)
	if err != nil {
		return err
	}
	start := time.Now()
	changes := make([]*change, c.n)
	for i := range c.n {
		gap := c.gapMin + time.Duration(rand.Int64N(int64(c.gapMax-c.gapMin)+1))
		time.Sleep(gap)
		ch := &change{i: i, value: value(i), sent: time.Now()}
		if _, err := api.Run(ctx, set(ch.value)...); err != nil {
			return fmt.Errorf("change %d: %w", i, err)
		}
		ch.done = time.Now()
		changes[i] = ch
		fmt.Fprintf(os.Stderr, "\r%s %s %d/%d", c.label, c.scenario, i+1, c.n)
	}
	fmt.Fprintln(os.Stderr)
	// The last change gets the full timeout; earlier ones had their gaps.
	deadline := time.Now().Add(c.timeout)
	last := changes[c.n-1].value
	for time.Now().Before(deadline) {
		mu.Lock()
		_, ok := first[last]
		mu.Unlock()
		if ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	elapsed := time.Since(start)
	rest1, err := restRequests(c.metrics, c.target)
	if err != nil {
		return err
	}

	mu.Lock()
	var lat []time.Duration
	for _, ch := range changes {
		if at, ok := first[ch.value]; ok {
			ch.seen, ch.arrived = true, at
			ch.latency, ch.sinceSent = at.Sub(ch.done), at.Sub(ch.sent)
			lat = append(lat, ch.latency)
		}
	}
	mu.Unlock()

	if c.csvPath != "" {
		if err := writeChanges(c, changes); err != nil {
			return err
		}
	}
	return summarize(c, len(changes), lat, rest1-rest0, elapsed)
}

func writeChanges(c config, changes []*change) error {
	f, err := os.Create(c.csvPath)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	w.Write([]string{"label", "scenario", "i", "value", "sent_unix_ns", "done_unix_ns", "arrived_unix_ns", "seen", "latency_ms", "since_sent_ms"}) //nolint:errcheck
	for _, ch := range changes {
		arr, l, s := "", "", ""
		if ch.seen {
			arr = strconv.FormatInt(ch.arrived.UnixNano(), 10)
			l = fmt.Sprintf("%.3f", ms(ch.latency))
			s = fmt.Sprintf("%.3f", ms(ch.sinceSent))
		}
		w.Write([]string{c.label, c.scenario, strconv.Itoa(ch.i), ch.value, strconv.FormatInt(ch.sent.UnixNano(), 10), //nolint:errcheck
			strconv.FormatInt(ch.done.UnixNano(), 10), arr, strconv.FormatBool(ch.seen), l, s})
	}
	w.Flush()
	return w.Error()
}

func runSample(ctx context.Context, c config) error {
	path := &pb.Path{Elem: []*pb.PathElem{elem("interfaces"), elem("interface", "name", c.iface), elem("state"), elem("counters"), elem("in-octets")}}
	list := &pb.SubscriptionList{Prefix: &pb.Path{Target: c.target}, Mode: pb.SubscriptionList_STREAM, Encoding: pb.Encoding_PROTO,
		Subscription: []*pb.Subscription{{Path: path, Mode: pb.SubscriptionMode_SAMPLE, SampleInterval: uint64(c.sampleInterval)}}}
	rest0, err := restRequests(c.metrics, c.target)
	if err != nil {
		return err
	}
	start := time.Now()
	arrivals, stop, err := subscribe(ctx, c, list)
	if err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	var got []arrival
	timer := time.After(c.duration)
loop:
	for {
		select {
		case a, ok := <-arrivals:
			if !ok {
				break loop
			}
			got = append(got, a)
		case <-timer:
			break loop
		}
	}
	stop()
	elapsed := time.Since(start)
	rest1, err := restRequests(c.metrics, c.target)
	if err != nil {
		return err
	}
	var gaps []time.Duration
	repeats := 0
	for i := 1; i < len(got); i++ {
		gaps = append(gaps, got[i].at.Sub(got[i-1].at))
		if got[i].value == got[i-1].value {
			repeats++
		}
	}
	if c.csvPath != "" {
		f, err := os.Create(c.csvPath)
		if err != nil {
			return err
		}
		w := csv.NewWriter(f)
		w.Write([]string{"label", "scenario", "i", "arrived_unix_ns", "value", "gap_ms"}) //nolint:errcheck
		for i, a := range got {
			g := ""
			if i > 0 {
				g = fmt.Sprintf("%.3f", ms(gaps[i-1]))
			}
			w.Write([]string{c.label, c.scenario, strconv.Itoa(i), strconv.FormatInt(a.at.UnixNano(), 10), a.value, g}) //nolint:errcheck
		}
		w.Flush()
		f.Close()
	}
	fmt.Printf("%s sample: %d updates, %d with the same value as the one before\n", c.label, len(got), repeats)
	return summarize(c, len(got), gaps, rest1-rest0, elapsed)
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func pct(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return math.NaN()
	}
	i := int(math.Ceil(p/100*float64(len(sorted)))) - 1
	return ms(sorted[max(0, min(i, len(sorted)-1))])
}

// summarize prints and appends one line. For changes, values are latencies
// and n-len(values) changes were missed; for sample, values are the gaps
// between updates.
func summarize(c config, n int, values []time.Duration, rest float64, elapsed time.Duration) error {
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	var sum time.Duration
	for _, v := range values {
		sum += v
	}
	mean := math.NaN()
	if len(values) > 0 {
		mean = ms(sum) / float64(len(values))
	}
	missed := n - len(values)
	if c.scenario == "sample" {
		missed = 0
	}
	perMin := rest / elapsed.Minutes()
	header := "label\tscenario\tn\tseen\tmissed\tmin_ms\tp50_ms\tp90_ms\tp99_ms\tmax_ms\tmean_ms\trest_requests\trest_per_min\tduration_s\n"
	line := fmt.Sprintf("%s\t%s\t%d\t%d\t%d\t%.1f\t%.1f\t%.1f\t%.1f\t%.1f\t%.1f\t%.0f\t%.1f\t%.0f\n",
		c.label, c.scenario, n, len(values), missed, pct(values, 0), pct(values, 50), pct(values, 90), pct(values, 99), pct(values, 100), mean,
		rest, perMin, elapsed.Seconds())
	fmt.Print(header, line)
	if c.summaryPath == "" {
		return nil
	}
	_, statErr := os.Stat(c.summaryPath)
	f, err := os.OpenFile(c.summaryPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if os.IsNotExist(statErr) {
		f.WriteString(header) //nolint:errcheck
	}
	_, err = f.WriteString(line)
	return err
}

// rawListen runs /interface/listen on a session of its own and reports the
// bridge's MTU from each "!re" as an arrival.
func rawListen(ctx context.Context, c config) (<-chan arrival, error) {
	api, err := dialAPI(ctx, c)
	if err != nil {
		return nil, err
	}
	out := make(chan arrival, 4096)
	go func() {
		defer close(out)
		defer api.Close()
		api.Listen(ctx, "interface", func(r rosapi.Reply) { //nolint:errcheck
			if r.Attrs["name"] == c.bridge {
				out <- arrival{at: time.Now(), path: "/interface/mtu", value: r.Attrs["mtu"]}
			}
		})
	}()
	time.Sleep(200 * time.Millisecond) // the device takes the listen before the first change
	return out, nil
}
