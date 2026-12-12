package model

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	ethMonitorFields = []string{
		"rate", "full-duplex", "status",
		"sfp-module-present", "sfp-vendor-name", "sfp-vendor-part-number", "sfp-vendor-revision", "sfp-tx-fault",
		"sfp-temperature", "sfp-supply-voltage", "sfp-tx-bias-current", "sfp-tx-power", "sfp-rx-power",
	}
	number = regexp.MustCompile(`^(-?\d+(?:\.\d+)?)([A-Za-z]*)$`)
)

// joinMonitor returns the records of resource with the listed fields of
// "<resource>/monitor" copied in, matched by name. Monitor rows hold more than
// is exposed (an SFP's serial number and EEPROM), so only listed fields are copied.
func joinMonitor(f Fetch, resource string, fields []string) ([]Row, error) {
	rows, err := f(resource)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range rows {
		if id := str2(r, ".id"); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return rows, nil
	}
	mon, err := f(monitorResource(resource, strings.Join(ids, ",")))
	if err != nil {
		return nil, err
	}
	byName := map[string]Row{}
	for _, m := range mon {
		byName[str2(m, "name")] = m
	}
	out := make([]Row, 0, len(rows))
	for _, r := range rows {
		c := copyRow(r)
		for _, k := range fields {
			if v, ok := byName[str2(r, "name")][k]; ok {
				c[k] = v
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// measured reads a number with an optional unit suffix. divisor maps each
// accepted suffix, "" for none, to the divisor that converts into the leaf's unit.
func measured(field string, divisor map[string]float64) func(Row) (any, bool) {
	return func(r Row) (any, bool) {
		m := number.FindStringSubmatch(str2(r, field))
		if m == nil {
			return nil, false
		}
		d, ok := divisor[m[2]]
		if !ok {
			return nil, false
		}
		v, err := strconv.ParseFloat(m[1], 64)
		return v / d, err == nil
	}
}

// monitorRate maps the negotiated rate of the monitor ("10Gbps", "2.5Gbps",
// "100Mbps") to an ETHERNET_SPEED.
func monitorRate(rate string) (string, bool) {
	speed, ok := strings.CutSuffix(rate, "bps")
	if !ok {
		return "", false
	}
	return portSpeed(speed)
}

var tEthMonitor = &Table{Needs: []string{"interface/ethernet"}, Load: func(f Fetch) ([]Row, error) {
	return joinMonitor(f, "interface/ethernet", ethMonitorFields)
}}

// tTransceiver has the ports that report an SFP cage.
var tTransceiver = &Table{Needs: tEthMonitor.Needs, Load: func(f Fetch) ([]Row, error) {
	rows, err := tEthMonitor.Load(f)
	if err != nil {
		return nil, err
	}
	var out []Row
	for _, r := range rows {
		if _, ok := r["sfp-module-present"]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}}

func (m *Model) addEthMonitor() {
	keys := keyFns{"name": keyField("name")}
	const eth = "/interfaces/interface[name]/ethernet/state/"
	m.add(eth+"negotiated-port-speed", tEthMonitor, keys, String, func(r Row) (any, bool) {
		return monitorRate(str2(r, "rate"))
	}, withIdentity(ifEthernet))
	m.add(eth+"negotiated-duplex-mode", tEthMonitor, keys, String, func(r Row) (any, bool) {
		if _, ok := r["rate"]; !ok {
			return nil, false
		}
		full, ok := rosBool(r, "full-duplex")
		if !ok {
			return nil, false
		}
		if full {
			return "FULL", true
		}
		return "HALF", true
	})

	const c = "/components/component[name]/"
	m.add(c+"state/name", tTransceiver, keys, String, str("name"))
	m.add(c+"state/type", tTransceiver, keys, String, constant("TRANSCEIVER"), withIdentity(platformTypes))
	m.add(c+"state/part-no", tTransceiver, keys, String, str("sfp-vendor-part-number"))
	m.add(c+"state/temperature/instant", tTransceiver, keys, Decimal, measured("sfp-temperature", map[string]float64{"": 1, "C": 1}))
	const x = c + "transceiver/state/"
	m.add(x+"present", tTransceiver, keys, String, func(r Row) (any, bool) {
		present, ok := rosBool(r, "sfp-module-present")
		if present {
			return "PRESENT", ok
		}
		return "NOT_PRESENT", ok
	})
	m.add(x+"vendor", tTransceiver, keys, String, str("sfp-vendor-name"))
	m.add(x+"vendor-rev", tTransceiver, keys, String, str("sfp-vendor-revision"))
	m.add(x+"fault-condition", tTransceiver, keys, Bool, boolField("sfp-tx-fault"))
	m.add(x+"supply-voltage/instant", tTransceiver, keys, Decimal, measured("sfp-supply-voltage", map[string]float64{"": 1, "V": 1}))
	m.add(x+"laser-bias-current/instant", tTransceiver, keys, Decimal, measured("sfp-tx-bias-current", map[string]float64{"": 1, "mA": 1}))
	m.add(x+"output-power/instant", tTransceiver, keys, Decimal, measured("sfp-tx-power", map[string]float64{"": 1, "dBm": 1}))
	m.add(x+"input-power/instant", tTransceiver, keys, Decimal, measured("sfp-rx-power", map[string]float64{"": 1, "dBm": 1}))
}
