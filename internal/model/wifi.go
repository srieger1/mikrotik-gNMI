package model

import "strconv"

// tWifiClient has the clients in the Wi-Fi registration table, under the
// device's own identity. On a CAPsMAN manager the table covers every managed AP.
var tWifiClient = &Table{Needs: []string{"interface/wifi/registration-table", "system/identity"}, Load: func(f Fetch) ([]Row, error) {
	clients, err := f("interface/wifi/registration-table")
	if err != nil {
		return nil, err
	}
	identity, err := f("system/identity")
	if err != nil || len(identity) != 1 {
		return nil, err
	}
	var out []Row
	for _, c := range clients {
		r := copyRow(c)
		r["host"] = identity[0]["name"]
		out = append(out, r)
	}
	return out, nil
}}

// mbps converts a RouterOS rate in bits per second to Mbps.
func mbps(field string) func(Row) (any, bool) {
	return func(r Row) (any, bool) {
		n, err := strconv.ParseUint(str2(r, field), 10, 64)
		return n / 1_000_000, err == nil
	}
}

func (m *Model) addWifi() {
	keys := keyFns{"access-point.hostname": keyField("host"), "ssid.name": keyField("ssid"), "client.mac": keyField("mac-address")}
	const c = "/access-points/access-point[hostname]/ssids/ssid[name]/clients/client[mac]/"
	m.add(c+"state/mac", tWifiClient, keys, String, str("mac-address"))
	m.add(c+"client-rf/state/rssi", tWifiClient, keys, Int64, func(r Row) (any, bool) {
		n, err := strconv.ParseInt(str2(r, "signal"), 10, 64)
		return n, err == nil
	})
	m.add(c+"client-rf/state/rx-phy-rate", tWifiClient, keys, Uint32, mbps("rx-rate"))
	m.add(c+"client-rf/state/tx-phy-rate", tWifiClient, keys, Uint32, mbps("tx-rate"))
	m.add(c+"client-connection/state/connection-time", tWifiClient, keys, Uint64, func(r Row) (any, bool) {
		d, err := parseDuration(str2(r, "uptime"))
		return uint64(m.Now().Add(-d).UnixNano()), err == nil
	})
	m.add(c+"client-connection/state/ipv4-address", tWifiClient, keys, LeafList, func(r Row) (any, bool) {
		a := str2(r, "dhcp-address")
		return []string{a}, a != ""
	})
}
