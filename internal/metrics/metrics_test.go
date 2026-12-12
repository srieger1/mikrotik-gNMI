package metrics

import (
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLabelCapsAtMaxTargets(t *testing.T) {
	m := New()
	for i := 0; i < MaxTargets; i++ {
		n := fmt.Sprintf("t%d", i)
		if got := m.Label(n); got != n {
			t.Fatalf("Label(%q) = %q", n, got)
		}
	}
	if got := m.Label("extra"); got != "other" {
		t.Errorf("past the cap: %q, want other", got)
	}
	if got := m.Label("t0"); got != "t0" {
		t.Errorf("known name after the cap: %q", got)
	}
	if got := m.Label(""); got != "none" {
		t.Errorf("empty: %q, want none", got)
	}
}

func TestHandlerServesAllFamilies(t *testing.T) {
	m := New()
	m.ObserveREST("switch1", "interface", "GET", "", time.Millisecond)
	m.InFlight("switch1", 1)
	m.RPC("switch1", "/gnmi.gNMI/Get", "OK")
	m.Subscription("switch1", "STREAM", 1)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	b, _ := io.ReadAll(rec.Body)
	for _, name := range []string{
		"mikrotik_gnmi_rest_requests_total", "mikrotik_gnmi_rest_request_duration_seconds_bucket",
		"mikrotik_gnmi_rest_in_flight", "mikrotik_gnmi_rpc_requests_total",
		"mikrotik_gnmi_subscriptions_active", "go_goroutines", "process_",
	} {
		if !strings.Contains(string(b), name) {
			t.Errorf("missing %s", name)
		}
	}
}
