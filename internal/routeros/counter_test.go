package routeros

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func testClient(t *testing.T) *Client {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rest/missing" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	f := &Fleet{Domain: "example.com", Port: port, Roots: roots,
		Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")},
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}}
	c, err := f.Client("example", "u", "p")
	if err != nil {
		t.Fatal(err)
	}
	c.base = "https://" + srv.Listener.Addr().String() + "/rest"
	c.http = srv.Client()
	return c
}

func TestCounterCountsEveryRESTCall(t *testing.T) {
	c := testClient(t)
	ctx, n := WithCounter(context.Background())
	c.Rows(ctx, "interface")
	c.Rows(ctx, "missing")
	c.Command(ctx, "interface/ethernet/monitor", nil)
	if n.Calls() != 3 {
		t.Errorf("calls = %d, want 3", n.Calls())
	}
	if n.Elapsed() <= 0 {
		t.Error("elapsed time was not recorded")
	}
}

func TestCallsWithoutCounterWork(t *testing.T) {
	if _, err := testClient(t).Rows(context.Background(), "interface"); err != nil {
		t.Fatal(err)
	}
}
