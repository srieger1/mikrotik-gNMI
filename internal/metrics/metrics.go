// Package metrics holds the agent's Prometheus registry and metrics.
package metrics

import (
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// MaxTargets is how many distinct target names get their own label value.
const MaxTargets = 256

type Metrics struct {
	reg       *prometheus.Registry
	requests  *prometheus.CounterVec
	errors    *prometheus.CounterVec
	duration  *prometheus.HistogramVec
	inFlight  *prometheus.GaugeVec
	gateWaits *prometheus.CounterVec
	gateSecs  *prometheus.CounterVec
	rpcs      *prometheus.CounterVec
	subs      *prometheus.GaugeVec

	mu     sync.Mutex
	labels map[string]struct{}
}

func New() *Metrics {
	m := &Metrics{reg: prometheus.NewRegistry(), labels: map[string]struct{}{}}
	m.requests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "mikrotik_gnmi_rest_requests_total",
		Help: "REST requests sent to devices.",
	}, []string{"target", "resource", "method"})
	m.errors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "mikrotik_gnmi_rest_errors_total",
		Help: "REST requests that failed, by error class.",
	}, []string{"target", "error_class"})
	m.duration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "mikrotik_gnmi_rest_request_duration_seconds",
		Help:    "Time of the REST exchange, without the wait for a slot.",
		Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
	}, []string{"target"})
	m.inFlight = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "mikrotik_gnmi_rest_in_flight",
		Help: "REST requests holding a slot on a device.",
	}, []string{"target"})
	m.gateWaits = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "mikrotik_gnmi_rest_gate_waits_total",
		Help: "REST requests that had to queue because every slot on the device was taken.",
	}, []string{"target"})
	m.gateSecs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "mikrotik_gnmi_rest_gate_wait_seconds_total",
		Help: "Seconds REST requests spent queued for a slot on the device.",
	}, []string{"target"})
	m.rpcs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "mikrotik_gnmi_rpc_requests_total",
		Help: "gNMI and gNOI calls by full method and gRPC code.",
	}, []string{"target", "rpc", "code"})
	m.subs = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "mikrotik_gnmi_subscriptions_active",
		Help: "Open Subscribe streams.",
	}, []string{"target", "mode"})
	m.reg.MustRegister(m.requests, m.errors, m.duration, m.inFlight, m.gateWaits, m.gateSecs, m.rpcs, m.subs,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Label bounds target cardinality: names beyond MaxTargets become "other" and
// an empty name becomes "none".
func (m *Metrics) Label(target string) string {
	if target == "" {
		return "none"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.labels[target]; ok {
		return target
	}
	if len(m.labels) >= MaxTargets {
		return "other"
	}
	m.labels[target] = struct{}{}
	return target
}

// InFlight adds delta to the gauge of REST requests holding a slot.
func (m *Metrics) InFlight(target string, delta float64) {
	m.inFlight.WithLabelValues(m.Label(target)).Add(delta)
}

// GateQueued counts one REST request that found every slot on the device taken.
func (m *Metrics) GateQueued(target string) {
	m.gateWaits.WithLabelValues(m.Label(target)).Inc()
}

// GateWaited adds the time a queued request waited, whether it got a slot or gave up.
func (m *Metrics) GateWaited(target string, d time.Duration) {
	m.gateSecs.WithLabelValues(m.Label(target)).Add(d.Seconds())
}

// ObserveREST records one finished REST exchange. errClass is empty on success.
func (m *Metrics) ObserveREST(target, resource, method, errClass string, d time.Duration) {
	t := m.Label(target)
	m.requests.WithLabelValues(t, resource, method).Inc()
	m.duration.WithLabelValues(t).Observe(d.Seconds())
	if errClass != "" {
		m.errors.WithLabelValues(t, errClass).Inc()
	}
}

func (m *Metrics) RPC(target, rpc, code string) {
	m.rpcs.WithLabelValues(m.Label(target), rpc, code).Inc()
}

// Subscription adds delta to the gauge of open Subscribe streams.
func (m *Metrics) Subscription(target, mode string, delta float64) {
	m.subs.WithLabelValues(m.Label(target), mode).Add(delta)
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{})
}
