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

func TestAgentUpdateCommandValidate(t *testing.T) {
	valid := AgentUpdateCommand{
		TargetVersion:  "main-ab7c055",
		ExpectedSHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid sha256 to pass: %v", err)
	}
	for _, bad := range []string{"", "not-hex", "1234", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b85;rm"} {
		cmd := AgentUpdateCommand{ExpectedSHA256: bad}
		if err := cmd.Validate(); err == nil {
			t.Fatalf("expected invalid sha256 %q to fail", bad)
		}
	}
}
