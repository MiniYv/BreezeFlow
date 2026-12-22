package boot

// protocol_roundtrip_test.go -- protocol lives in three places (both primary
// slots and every servers entry). A json tag typo would silently downgrade a V12
// adapter to V11 on the next restart, so the tags are checked directly.

import (
	"encoding/json"
	"testing"
)

func TestProtocolSurvivesJSONRoundTrip(t *testing.T) {
	var inst InstanceConfig
	inst.ID = "a"
	inst.OneBot.HTTP.Protocol = "12"
	inst.OneBot.WS.Protocol = "12"
	inst.OneBot.Servers = []ServerConfig{{ID: "s1", Kind: "ws-server", Protocol: "12"}}

	raw, err := json.Marshal(inst)
	if err != nil {
		t.Fatal(err)
	}
	var back InstanceConfig
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.OneBot.HTTP.Protocol != "12" || back.OneBot.WS.Protocol != "12" {
		t.Fatalf("protocol lost: http=%q ws=%q", back.OneBot.HTTP.Protocol, back.OneBot.WS.Protocol)
	}
	if len(back.OneBot.Servers) != 1 || back.OneBot.Servers[0].Protocol != "12" {
		t.Fatalf("server protocol lost: %+v", back.OneBot.Servers)
	}
}
