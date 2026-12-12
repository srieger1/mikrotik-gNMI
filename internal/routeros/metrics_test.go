package routeros

import (
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/n4tash4/mikrotik-gNMI/internal/metrics"
)

const (
	testUser = "testuser"
	testPass = "s3cretpw"
)

func metricsClient(t *testing.T) (*Client, *metrics.Metrics, *httptest.Server) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/missing":
			http.NotFound(w, r)
		case "/rest/boom":
			http.Error(w, "oops", http.StatusInternalServerError)
		case "/rest/slow":
			<-r.Context().Done()
		case "/rest/garbage":
			w.Write([]byte(`{`))
		default:
			w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	m := metrics.New()
	f := &Fleet{Domain: "example.com", Port: port, Roots: roots, Metrics: m,
		Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")},
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}}
	c, err := f.Client("switch1", testUser, testPass)
	if err != nil {
		t.Fatal(err)
	}
	c.base = "https://" + srv.Listener.Addr().String() + "/rest"
	c.http = srv.Client()
	return c, m, srv
}

func scrape(t *testing.T, m *metrics.Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	b, _ := io.ReadAll(rec.Body)
	return string(b)
}

func has(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(out, l+"\n") {
			t.Errorf("missing line %q in:\n%s", l, out)
		}
	}
}

func TestMetricsSuccessAndHTTPErrors(t *testing.T) {
	c, m, _ := metricsClient(t)
	ctx := context.Background()
	c.Rows(ctx, "interface")
	c.Rows(ctx, "interface?name=ether1")
	c.Rows(ctx, "missing")
	c.Rows(ctx, "boom")
	c.Rows(ctx, "garbage")
	c.PatchItem(ctx, "ip/address", "*1F", map[string]any{"comment": "x"})
	out := scrape(t, m)
	has(t, out,
		`mikrotik_gnmi_rest_requests_total{method="GET",resource="interface",target="switch1"} 2`,
		`mikrotik_gnmi_rest_requests_total{method="GET",resource="missing",target="switch1"} 1`,
		`mikrotik_gnmi_rest_requests_total{method="GET",resource="boom",target="switch1"} 1`,
		`mikrotik_gnmi_rest_requests_total{method="PATCH",resource="ip/address",target="switch1"} 1`,
		`mikrotik_gnmi_rest_errors_total{error_class="4xx",target="switch1"} 1`,
		`mikrotik_gnmi_rest_errors_total{error_class="5xx",target="switch1"} 1`,
		`mikrotik_gnmi_rest_errors_total{error_class="decode",target="switch1"} 1`,
		`mikrotik_gnmi_rest_request_duration_seconds_count{target="switch1"} 6`,
		`mikrotik_gnmi_rest_in_flight{target="switch1"} 0`,
	)
	for _, bad := range []string{"*1F", "name=ether1", testUser, testPass, "127.0.0.1"} {
		if strings.Contains(out, bad) {
			t.Errorf("scrape contains %q", bad)
		}
	}
	for _, want := range []string{"go_goroutines", "process_"} {
		if !strings.Contains(out, want) {
			t.Errorf("scrape lacks %s", want)
		}
	}
}

func TestMetricsTimeout(t *testing.T) {
	c, m, _ := metricsClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Rows(ctx, "slow"); err == nil {
		t.Fatal("want an error")
	}
	has(t, scrape(t, m),
		`mikrotik_gnmi_rest_requests_total{method="GET",resource="slow",target="switch1"} 1`,
		`mikrotik_gnmi_rest_errors_total{error_class="timeout",target="switch1"} 1`,
		`mikrotik_gnmi_rest_in_flight{target="switch1"} 0`,
	)
}

func TestMetricsCanceled(t *testing.T) {
	c, m, _ := metricsClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	c.Rows(ctx, "slow")
	has(t, scrape(t, m), `mikrotik_gnmi_rest_errors_total{error_class="canceled",target="switch1"} 1`)
}

func TestMetricsConnectionRefused(t *testing.T) {
	c, m, srv := metricsClient(t)
	srv.Close()
	if _, err := c.Rows(context.Background(), "interface"); err == nil {
		t.Fatal("want an error")
	}
	has(t, scrape(t, m),
		`mikrotik_gnmi_rest_requests_total{method="GET",resource="interface",target="switch1"} 1`,
		`mikrotik_gnmi_rest_errors_total{error_class="connection",target="switch1"} 1`,
	)
}

func TestMetricsInFlightWhileHeld(t *testing.T) {
	c, m, _ := metricsClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Rows(ctx, "slow"); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(scrape(t, m), `mikrotik_gnmi_rest_in_flight{target="switch1"} 1`+"\n") {
		if time.Now().After(deadline) {
			t.Fatal("gauge never reached 1")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	has(t, scrape(t, m), `mikrotik_gnmi_rest_in_flight{target="switch1"} 0`)
}

func TestMetricResource(t *testing.T) {
	for in, want := range map[string]string{
		"interface":                  "interface",
		"/interface/":                "interface",
		"interface?name=ether1":      "interface",
		"ip/address/*1F":             "ip/address",
		"ip/firewall/filter/*A/move": "ip/firewall/filter/move",
		"interface/ethernet/monitor": "interface/ethernet/monitor",
	} {
		if got := metricResource(in); got != want {
			t.Errorf("metricResource(%q) = %q, want %q", in, got, want)
		}
	}
}
