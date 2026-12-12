package model

import (
	"testing"
	"time"

	pb "github.com/openconfig/gnmi/proto/gnmi"
)

func TestWifiClients(t *testing.T) {
	d := fixture()
	withRows(d, "interface/wifi/registration-table",
		Row{".id": "*1", "interface": "cap-wifi1", "ssid": "example-net", "mac-address": "00:00:5E:00:53:21", "signal": "-44",
			"rx-rate": "2401900000", "tx-rate": "2161300000", "uptime": "1h3m20s", "dhcp-address": "192.0.2.50"},
		Row{".id": "*2", "interface": "cap-wifi1", "ssid": "example-net", "mac-address": "00:00:5E:00:53:22", "signal": "-71", "uptime": "12s"},
	)
	got := get(t, d, pb.GetRequest_STATE, "/access-points")
	const a = "/access-points/access-point[hostname=sw1]/ssids/ssid[name=example-net]/clients/client[mac=00:00:5E:00:53:21]/"
	const b = "/access-points/access-point[hostname=sw1]/ssids/ssid[name=example-net]/clients/client[mac=00:00:5E:00:53:22]/"
	expect(t, got, map[string]any{
		a + "state/mac":                               "00:00:5E:00:53:21",
		a + "client-rf/state/rssi":                    int64(-44),
		a + "client-rf/state/rx-phy-rate":             uint64(2401),
		a + "client-rf/state/tx-phy-rate":             uint64(2161),
		a + "client-connection/state/connection-time": uint64(time.Date(2026, 11, 26, 12, 11, 17, 0, time.UTC).UnixNano()),
		a + "client-connection/state/ipv4-address":    []string{"192.0.2.50"},
		b + "client-rf/state/rssi":                    int64(-71),
	})
	absent(t, got, b+"client-rf/state/rx-phy-rate", b+"client-connection/state/ipv4-address")
}

func TestWifiClientsAbsentWithoutTable(t *testing.T) {
	d := fixture()
	if got := get(t, d, pb.GetRequest_STATE, "/access-points"); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}
