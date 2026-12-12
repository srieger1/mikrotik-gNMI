package model

import (
	"testing"

	pb "github.com/openconfig/gnmi/proto/gnmi"
)

func TestLACPMembers(t *testing.T) {
	d := fixture()
	withRows(d, "interface/bonding",
		Row{".id": "*26", "name": "bond1", "mode": "802.3ad", "slaves": "sfp1,sfp2"},
		Row{".id": "*27", "name": "bond2", "mode": "active-backup", "slaves": "sfp3"},
	)
	d.data["interface/bonding/monitor *26"] = []Row{{"mode": "802.3ad", "active-ports": "sfp1", "inactive-ports": "sfp2",
		"lacp-system-id": "00:00:5E:00:53:10", "lacp-system-priority": "65535"}}
	got := get(t, d, pb.GetRequest_STATE, "/lacp")
	const m1 = "/lacp/interfaces/interface[name=bond1]/members/member[interface=sfp1]/state/"
	const m2 = "/lacp/interfaces/interface[name=bond1]/members/member[interface=sfp2]/state/"
	expect(t, got, map[string]any{
		m1 + "interface": "sfp1", m1 + "synchronization": "IN_SYNC", m1 + "collecting": true, m1 + "distributing": true,
		m1 + "aggregatable": true, m1 + "system-id": "00:00:5E:00:53:10",
		m2 + "synchronization": "OUT_SYNC", m2 + "collecting": false, m2 + "distributing": false, m2 + "aggregatable": false,
	})
	absent(t, got, "/lacp/interfaces/interface[name=bond2]/members/member[interface=sfp3]/state/interface")
	if d.commands["interface/bonding/monitor *27"] != 0 {
		t.Error("a bond that is not 802.3ad was monitored")
	}
}
