package model

// MonitoringModule is a custom tree for monitoring data OpenConfig has no leaf for.
const MonitoringModule = "mikrotik-monitoring"

// Container rows hold environment variables and keys, so the leaves below read
// four named fields and nothing else.
var tContainer = &Table{Resource: "container"}

// tDHCPServer has one row per DHCP server with its lease counts.
var tDHCPServer = &Table{Needs: []string{"ip/dhcp-server", "ip/dhcp-server/lease"}, Load: func(f Fetch) ([]Row, error) {
	servers, err := f("ip/dhcp-server")
	if err != nil {
		return nil, err
	}
	leases, err := f("ip/dhcp-server/lease")
	if err != nil {
		return nil, err
	}
	total, bound := map[string]uint64{}, map[string]uint64{}
	for _, l := range leases {
		s := str2(l, "server")
		total[s]++
		if str2(l, "status") == "bound" {
			bound[s]++
		}
	}
	var out []Row
	for _, s := range servers {
		n := str2(s, "name")
		out = append(out, Row{"name": n, "total": total[n], "bound": bound[n]})
	}
	return out, nil
}}

var tConntrack = &Table{Resource: "ip/firewall/connection/tracking", Single: true}

func (m *Model) addMonitoring() {
	const base = "/" + MonitoringModule

	bk := keyFns{"session.address": keyField("addr")}
	const bgp = base + "/bgp-sessions/session[address]/state/"
	for leaf, field := range map[string]string{
		"messages-sent": "messages-sent", "messages-received": "messages-received",
		"bytes-sent": "bytes-sent", "bytes-received": "bytes-received",
	} {
		m.add(bgp+leaf, tBGP, bk, Uint64, uintField(field))
	}
	m.add(bgp+"uptime", tBGP, bk, Uint64, func(r Row) (any, bool) {
		if str2(r, "state") != "ESTABLISHED" {
			return nil, false
		}
		d, err := parseDuration(str2(r, "uptime"))
		return uint64(d), err == nil
	})

	ck := keyFns{"container.name": keyField("name")}
	const ctr = base + "/containers/container[name]/state/"
	m.add(ctr+"running", tContainer, ck, Bool, boolField("running"))
	m.add(ctr+"memory-current", tContainer, ck, Uint64, uintField("memory-current"))
	m.add(ctr+"cpu-usage", tContainer, ck, Decimal, decimalField("cpu-usage"))
	m.add(ctr+"restart-count", tContainer, ck, Uint32, uintField("restart-count"))

	dk := keyFns{"server.name": keyField("name")}
	const dhcp = base + "/dhcp-servers/server[name]/state/"
	m.add(dhcp+"leases-total", tDHCPServer, dk, Uint32, uintValue("total"))
	m.add(dhcp+"leases-bound", tDHCPServer, dk, Uint32, uintValue("bound"))

	none := keyFns{}
	m.add(base+"/conntrack/state/entries", tConntrack, none, Uint32, uintField("total-entries"))
	m.add(base+"/conntrack/state/max-entries", tConntrack, none, Uint32, uintField("max-entries"))
}
