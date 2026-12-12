package model

import (
	"testing"

	pb "github.com/openconfig/gnmi/proto/gnmi"
)

func ethMonitorFixture() *fakeDevice {
	d := fixture()
	withRows(d, "interface/ethernet",
		Row{".id": "*1", "name": "ether1", "auto-negotiation": "true"},
		Row{".id": "*2", "name": "ether2", "auto-negotiation": "true"},
		Row{".id": "*3", "name": "ether3", "auto-negotiation": "true"},
		Row{".id": "*4", "name": "sfp1", "auto-negotiation": "true"},
		Row{".id": "*5", "name": "sfp2", "auto-negotiation": "true"},
		Row{".id": "*6", "name": "sfp3", "auto-negotiation": "true"},
	)
	d.data["interface/ethernet/monitor *1,*2,*3,*4,*5,*6"] = []Row{
		{"name": "ether1", "status": "link-ok", "rate": "2.5Gbps", "full-duplex": "true", "auto-negotiation": "done"},
		{"name": "ether2", "status": "link-ok", "rate": "100Mbps", "full-duplex": "false", "auto-negotiation": "done"},
		{"name": "ether3", "status": "no-link", "auto-negotiation": "done"},
		{"name": "sfp1", "status": "link-ok", "rate": "10Gbps", "full-duplex": "true", "sfp-module-present": "true",
			"sfp-vendor-name": "ACME", "sfp-vendor-part-number": "SFP-DAC-1M", "sfp-vendor-revision": "R", "sfp-vendor-serial": "SERIAL0001",
			"sfp-tx-fault": "false", "sfp-rx-loss": "false", "eeprom": "0000: 03 04 21"},
		{"name": "sfp2", "status": "link-ok", "rate": "10Gbps", "full-duplex": "true", "sfp-module-present": "true",
			"sfp-vendor-name": "ACME", "sfp-vendor-part-number": "SFP-LR-10G", "sfp-tx-fault": "true",
			"sfp-temperature": "48C", "sfp-supply-voltage": "3.286V", "sfp-tx-bias-current": "40mA", "sfp-tx-power": "-2.35dBm", "sfp-rx-power": "-5.1dBm"},
		{"name": "sfp3", "status": "no-link", "sfp-module-present": "false"},
	}
	return d
}

func TestNegotiatedSpeedAndDuplex(t *testing.T) {
	got := get(t, ethMonitorFixture(), pb.GetRequest_STATE, "/interfaces/interface/ethernet/state")
	expect(t, got, map[string]any{
		"/interfaces/interface[name=ether1]/ethernet/state/negotiated-port-speed":  "SPEED_2500MB",
		"/interfaces/interface[name=ether1]/ethernet/state/negotiated-duplex-mode": "FULL",
		"/interfaces/interface[name=ether2]/ethernet/state/negotiated-port-speed":  "SPEED_100MB",
		"/interfaces/interface[name=ether2]/ethernet/state/negotiated-duplex-mode": "HALF",
		"/interfaces/interface[name=sfp1]/ethernet/state/negotiated-port-speed":    "SPEED_10GB",
	})
	absent(t, got,
		"/interfaces/interface[name=ether3]/ethernet/state/negotiated-port-speed",
		"/interfaces/interface[name=ether3]/ethernet/state/negotiated-duplex-mode",
		"/interfaces/interface[name=sfp3]/ethernet/state/negotiated-port-speed")
}

func TestNegotiatedSpeedWithoutMonitorAnswer(t *testing.T) {
	d := ethMonitorFixture()
	delete(d.data, "interface/ethernet/monitor *1,*2,*3,*4,*5,*6")
	got := get(t, d, pb.GetRequest_STATE, "/interfaces/interface[name=ether1]/ethernet/state")
	absent(t, got, "/interfaces/interface[name=ether1]/ethernet/state/negotiated-port-speed")
}

func TestTransceiverComponent(t *testing.T) {
	got := get(t, ethMonitorFixture(), pb.GetRequest_STATE, "/components")
	const dac = "/components/component[name=sfp1]/"
	const lr = "/components/component[name=sfp2]/"
	expect(t, got, map[string]any{
		dac + "state/name":                                           "sfp1",
		dac + "state/type":                                           "TRANSCEIVER",
		dac + "state/part-no":                                        "SFP-DAC-1M",
		dac + "transceiver/state/present":                            "PRESENT",
		dac + "transceiver/state/vendor":                             "ACME",
		dac + "transceiver/state/vendor-rev":                         "R",
		dac + "transceiver/state/fault-condition":                    false,
		lr + "transceiver/state/fault-condition":                     true,
		lr + "state/temperature/instant":                             48.0,
		lr + "transceiver/state/supply-voltage/instant":              3.286,
		lr + "transceiver/state/laser-bias-current/instant":          40.0,
		lr + "transceiver/state/output-power/instant":                -2.35,
		lr + "transceiver/state/input-power/instant":                 -5.1,
		"/components/component[name=sfp3]/transceiver/state/present": "NOT_PRESENT",
	})
	absent(t, got,
		dac+"state/temperature/instant", dac+"transceiver/state/input-power/instant",
		"/components/component[name=ether1]/state/name", "/components/component[name=ether1]/transceiver/state/present")
	for k, v := range got {
		if s, ok := v.(string); ok && (s == "SERIAL0001" || s == "0000: 03 04 21") {
			t.Errorf("%s leaks %q", k, s)
		}
	}
}

func TestMonitorRate(t *testing.T) {
	for in, want := range map[string]string{"10Mbps": "SPEED_10MB", "1Gbps": "SPEED_1GB", "2.5Gbps": "SPEED_2500MB", "100Gbps": "SPEED_100GB"} {
		if got, ok := monitorRate(in); !ok || got != want {
			t.Errorf("%s = %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "10G-baseT-full", "7Gbps"} {
		if got, ok := monitorRate(in); ok {
			t.Errorf("%q = %q", in, got)
		}
	}
}
