package protocol

import "testing"

func TestSpeedtestCommandValidate(t *testing.T) {
	validCases := []SpeedtestCommand{
		{Engine: ""},
		{Engine: EngineOokla, Interface: "pppoe-wan", ServerID: "3633", TimeoutSec: 90},
		{Engine: EngineHTTPDirect, Interface: "wg0", TimeoutSec: 60},
		{Engine: EngineOokla, Interface: "auto"},
	}
	for i, tc := range validCases {
		if err := tc.Validate(); err != nil {
			t.Fatalf("case %d unexpectedly failed: %v", i, err)
		}
	}

	invalidCases := []SpeedtestCommand{
		{Engine: "bash"},
		{Engine: EngineOokla, Interface: "eth0; rm -rf /"},
		{Engine: EngineOokla, Interface: "$(whoami)"},
		{Engine: EngineOokla, ServerID: "3633 && id"},
		{Engine: EngineOokla, TimeoutSec: 5},
		{Engine: EngineOokla, TimeoutSec: 999},
	}
	for i, tc := range invalidCases {
		if err := tc.Validate(); err == nil {
			t.Fatalf("invalid case %d should have failed validation: %+v", i, tc)
		}
	}
}
