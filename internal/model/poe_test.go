package model

import (
	"testing"

	pb "github.com/openconfig/gnmi/proto/gnmi"
)

func poeFixture() *fakeDevice {
	d := fixture()
	withRows(d, "interface/ethernet/poe",
		Row{".id": "*B", "name": "ether9", "poe-out": "auto-on"},
		Row{".id": "*C", "name": "ether10", "poe-out": "auto-on"},
		Row{".id": "*D", "name": "ether11", "poe-out": "off"},
	)
	d.data["interface/ethernet/poe/monitor *B,*C,*D"] = []Row{
		{"name": "ether9", "poe-out-status": "powered-on", "poe-out-voltage": "27.9", "poe-out-current": "217", "poe-out-power": "6"},
		{"name": "ether10", "poe-out-status": "powered-on", "poe-out-voltage": "55.4V", "poe-out-current": "1.5A", "poe-out-power": "5.4W"},
		{"name": "ether11", "poe-out-status": "waiting-for-load"},
	}
	return d
}

func TestPoEState(t *testing.T) {
	got := get(t, poeFixture(), pb.GetRequest_STATE, "/interfaces/interface/ethernet/poe", "/mikrotik-monitoring/poe")
	expect(t, got, map[string]any{
		"/interfaces/interface[name=ether9]/ethernet/poe/state/enabled":     true,
		"/interfaces/interface[name=ether9]/ethernet/poe/state/power-used":  6.0,
		"/interfaces/interface[name=ether10]/ethernet/poe/state/power-used": 5.4,
		"/interfaces/interface[name=ether11]/ethernet/poe/state/enabled":    false,
		"/mikrotik-monitoring/poe/port[name=ether9]/state/status":           "powered-on",
		"/mikrotik-monitoring/poe/port[name=ether9]/state/voltage":          27.9,
		"/mikrotik-monitoring/poe/port[name=ether9]/state/current":          0.217,
		"/mikrotik-monitoring/poe/port[name=ether10]/state/voltage":         55.4,
		"/mikrotik-monitoring/poe/port[name=ether10]/state/current":         1.5,
		"/mikrotik-monitoring/poe/port[name=ether11]/state/status":          "waiting-for-load",
	})
	absent(t, got,
		"/interfaces/interface[name=ether11]/ethernet/poe/state/power-used",
		"/mikrotik-monitoring/poe/port[name=ether11]/state/voltage",
		"/mikrotik-monitoring/poe/port[name=ether11]/state/current")
}
