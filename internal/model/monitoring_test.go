package model

import (
	"fmt"
	"strings"
	"testing"

	pb "github.com/openconfig/gnmi/proto/gnmi"
)

func TestMonitoringModuleListedWithOwnOrganization(t *testing.T) {
	found := false
	for _, m := range Modules() {
		found = found || m == MonitoringModule
	}
	if !found || Organization(MonitoringModule) != Organization(CertificateModule) {
		t.Error("the monitoring module must be listed and defined by this project")
	}
}

func bgpMonitoringFixture() *fakeDevice {
	d := fullFixture()
	withRows(d, "routing/bgp/connection",
		Row{".id": "*1", "name": "peer", "remote.address": "192.0.2.2", "remote.as": "65001", "as": "65000"},
		Row{".id": "*2", "name": "idle-peer", "remote.address": "192.0.2.3", "remote.as": "65002", "as": "65000"},
	)
	withRows(d, "routing/bgp/session",
		Row{"name": "peer-1", "remote.address": "192.0.2.2", "remote.as": "65001", "local.as": "65000", "established": "true",
			"uptime": "1h2m3s500ms", "local.messages": "3364", "remote.messages": "3262", "local.bytes": "68820", "remote.bytes": "62122"},
	)
	return d
}

func TestBGPSessionCounters(t *testing.T) {
	got := get(t, bgpMonitoringFixture(), pb.GetRequest_STATE, "/mikrotik-monitoring/bgp-sessions")
	const s = "/mikrotik-monitoring/bgp-sessions/session[address=192.0.2.2]/state/"
	expect(t, got, map[string]any{
		s + "messages-sent": uint64(3364), s + "messages-received": uint64(3262),
		s + "bytes-sent": uint64(68820), s + "bytes-received": uint64(62122),
		s + "uptime": uint64(3723500000000),
	})
	absent(t, got,
		"/mikrotik-monitoring/bgp-sessions/session[address=192.0.2.3]/state/messages-sent",
		"/mikrotik-monitoring/bgp-sessions/session[address=192.0.2.3]/state/uptime")
}

func TestBGPSessionUptimeAbsentWhenDown(t *testing.T) {
	d := bgpMonitoringFixture()
	d.data["routing/bgp/session"][0]["established"] = "false"
	got := get(t, d, pb.GetRequest_STATE, "/mikrotik-monitoring/bgp-sessions")
	absent(t, got, "/mikrotik-monitoring/bgp-sessions/session[address=192.0.2.2]/state/uptime")
	expect(t, got, map[string]any{"/mikrotik-monitoring/bgp-sessions/session[address=192.0.2.2]/state/messages-sent": uint64(3364)})
}

func TestContainerLeavesNeverExposeEnvironment(t *testing.T) {
	secrets := []string{"TOPSECRET-TOKEN", "hunter2", "BEGIN PRIVATE KEY", "/secret/mount"}
	d := fixture()
	withRows(d, "container", Row{".id": "*1", "name": "app-arm64", "running": "true", "memory-current": "17801216", "cpu-usage": "18.1",
		"restart-count": "2", "env": "API_TOKEN=TOPSECRET-TOKEN", "env-current": "API_TOKEN=TOPSECRET-TOKEN,DB_PASSWORD=hunter2",
		"envlists": "keys", "cmd": "run --key BEGIN PRIVATE KEY", "mount": "/secret/mount", "remote-image": "registry.example.com/app:latest"})
	got := get(t, d, pb.GetRequest_ALL, "/mikrotik-monitoring")
	const c = "/mikrotik-monitoring/containers/container[name=app-arm64]/state/"
	expect(t, got, map[string]any{c + "running": true, c + "memory-current": uint64(17801216), c + "cpu-usage": 18.1, c + "restart-count": uint64(2)})
	for k, v := range got {
		if strings.HasPrefix(k, "/mikrotik-monitoring/containers") && !strings.HasPrefix(k, c) {
			t.Errorf("unexpected container leaf %s", k)
		}
		text := k + fmt.Sprint(v)
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("%s exposes %q", k, s)
			}
		}
	}
}

func TestContainerMissingPackage(t *testing.T) {
	if got := get(t, fixture(), pb.GetRequest_STATE, "/mikrotik-monitoring/containers"); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestDHCPServerLeaseCounts(t *testing.T) {
	d := fixture()
	withRows(d, "ip/dhcp-server", Row{".id": "*1", "name": "lan"}, Row{".id": "*2", "name": "idle"})
	withRows(d, "ip/dhcp-server/lease",
		Row{"server": "lan", "status": "bound"}, Row{"server": "lan", "status": "bound"}, Row{"server": "lan", "status": "waiting"},
		Row{"status": "bound"},
	)
	got := get(t, d, pb.GetRequest_STATE, "/mikrotik-monitoring/dhcp-servers")
	expect(t, got, map[string]any{
		"/mikrotik-monitoring/dhcp-servers/server[name=lan]/state/leases-total":  uint64(3),
		"/mikrotik-monitoring/dhcp-servers/server[name=lan]/state/leases-bound":  uint64(2),
		"/mikrotik-monitoring/dhcp-servers/server[name=idle]/state/leases-total": uint64(0),
		"/mikrotik-monitoring/dhcp-servers/server[name=idle]/state/leases-bound": uint64(0),
	})
}

func TestConntrack(t *testing.T) {
	d := fixture()
	withRows(d, "ip/firewall/connection/tracking", Row{"total-entries": "1385", "max-entries": "968704", "enabled": "auto"})
	got := get(t, d, pb.GetRequest_STATE, "/mikrotik-monitoring/conntrack")
	expect(t, got, map[string]any{
		"/mikrotik-monitoring/conntrack/state/entries":     uint64(1385),
		"/mikrotik-monitoring/conntrack/state/max-entries": uint64(968704),
	})
}
