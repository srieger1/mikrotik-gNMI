package model

import "slices"

// tLACPMember has one row per member of each 802.3ad bond. A bond's monitor
// row carries no name, so each bond is monitored on its own.
var tLACPMember = &Table{Needs: []string{"interface/bonding"}, Load: func(f Fetch) ([]Row, error) {
	bonds, err := f("interface/bonding")
	if err != nil {
		return nil, err
	}
	var out []Row
	for _, b := range bonds {
		id := str2(b, ".id")
		if str2(b, "mode") != "802.3ad" || id == "" {
			continue
		}
		mon, err := f(monitorResource("interface/bonding", id))
		if err != nil {
			return nil, err
		}
		if len(mon) != 1 {
			continue
		}
		active := splitComma(str2(mon[0], "active-ports"))
		for _, port := range splitComma(str2(b, "slaves")) {
			r := Row{"bond": str2(b, "name"), "member": port, "system-id": mon[0]["lacp-system-id"], "synced": slices.Contains(active, port)}
			out = append(out, r)
		}
	}
	return out, nil
}}

func (m *Model) addLACP() {
	keys := keyFns{"interface.name": keyField("bond"), "member.interface": keyField("member")}
	const c = "/lacp/interfaces/interface[name]/members/member[interface]/state/"
	m.add(c+"interface", tLACPMember, keys, String, str("member"))
	m.add(c+"synchronization", tLACPMember, keys, String, func(r Row) (any, bool) {
		if r["synced"] == true {
			return "IN_SYNC", true
		}
		return "OUT_SYNC", true
	})
	for _, leaf := range []string{"aggregatable", "collecting", "distributing"} {
		m.add(c+leaf, tLACPMember, keys, Bool, func(r Row) (any, bool) { return r["synced"] == true, true })
	}
	m.add(c+"system-id", tLACPMember, keys, String, str("system-id"))
}
