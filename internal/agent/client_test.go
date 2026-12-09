package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndSaveConfigs(t *testing.T) {
	dir := t.TempDir()

	// 1. Standard Linux key=value format
	linuxPath := filepath.Join(dir, "agent.conf")
	orig := Config{
		Server:     "https://speed.example.com",
		NodeID:     "node_123456",
		NodeSecret: "sec_abcdef",
		Name:       "Ubuntu-Server",
		GroupName:  "云主机",
	}
	if err := SaveConfig(linuxPath, orig); err != nil {
		t.Fatalf("SaveConfig linux failed: %v", err)
	}
	loaded, err := LoadConfig(linuxPath)
	if err != nil {
		t.Fatalf("LoadConfig linux failed: %v", err)
	}
	if loaded.Server != orig.Server || loaded.NodeID != orig.NodeID || loaded.NodeSecret != orig.NodeSecret || loaded.Name != orig.Name {
		t.Fatalf("linux config mismatch: got %+v want %+v", loaded, orig)
	}

	// 2. OpenWrt UCI format parsing
	uciPath := filepath.Join(dir, "uci-speedhub")
	uciText := `config agent 'main'
	option enabled '1'
	option server 'https://speed.example.com'
	option node_id 'node_owrt01'
	option node_secret 'sec_xyz789'
	option name 'NanoPi-R4S'
	option group_name '家庭网络'
`
	if err := os.WriteFile(uciPath, []byte(uciText), 0o600); err != nil {
		t.Fatalf("write uci sample: %v", err)
	}
	uciLoaded, err := LoadConfig(uciPath)
	if err != nil {
		t.Fatalf("LoadConfig uci failed: %v", err)
	}
	if uciLoaded.NodeID != "node_owrt01" || uciLoaded.NodeSecret != "sec_xyz789" || uciLoaded.Name != "NanoPi-R4S" {
		t.Fatalf("uci config mismatch: got %+v", uciLoaded)
	}
}
