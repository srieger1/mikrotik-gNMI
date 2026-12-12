package model

var tPoE = &Table{Needs: []string{"interface/ethernet/poe"}, Load: func(f Fetch) ([]Row, error) {
	return joinMonitor(f, "interface/ethernet/poe", []string{"poe-out-status", "poe-out-voltage", "poe-out-current", "poe-out-power"})
}}

var (
	watts = map[string]float64{"": 1, "W": 1}
	volts = map[string]float64{"": 1, "V": 1}
	amps  = map[string]float64{"": 1000, "mA": 1000, "A": 1}
)

func (m *Model) addPoE() {
	keys := keyFns{"name": keyField("name")}
	const oc = "/interfaces/interface[name]/ethernet/poe/state/"
	m.add(oc+"enabled", tPoE, keys, Bool, func(r Row) (any, bool) {
		mode := str2(r, "poe-out")
		return mode != "off", mode != ""
	})
	m.add(oc+"power-used", tPoE, keys, Decimal, measured("poe-out-power", watts))

	pk := keyFns{"port.name": keyField("name")}
	const port = "/" + MonitoringModule + "/poe/port[name]/state/"
	m.add(port+"status", tPoE, pk, String, str("poe-out-status"))
	m.add(port+"voltage", tPoE, pk, Decimal, measured("poe-out-voltage", volts))
	m.add(port+"current", tPoE, pk, Decimal, measured("poe-out-current", amps))
}
