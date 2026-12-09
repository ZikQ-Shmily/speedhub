package store

import (
	"path/filepath"
	"testing"

	"openwrt-speedhub/internal/protocol"
)

func TestStoreLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	tok, err := st.EnsureDefaultEnrollmentToken()
	if err != nil || tok.Token == "" {
		t.Fatalf("expected default enrollment token, err=%v", err)
	}

	if _, err := st.ValidateEnrollmentToken(tok.Token); err != nil {
		t.Fatalf("ValidateEnrollmentToken failed: %v", err)
	}

	nodeID, secret, err := st.RegisterNode(protocol.RegisterRequest{
		EnrollmentToken: tok.Token,
		Name:            "Ubuntu-VPS-01",
		GroupName:       "云主机",
		OSType:          "linux",
		OSInfo:          "Ubuntu 24.04.1 LTS",
		Model:           "KVM Virtual Machine",
		Arch:            "x86_64",
		AgentVersion:    "v1.0.0",
		HasOokla:        true,
		WanIP:           "1.2.3.4",
		Interfaces:      []protocol.NetInterface{{Name: "eth0", IP: "1.2.3.4", Status: "up"}},
	}, tok.DefaultGroup)
	if err != nil {
		t.Fatalf("RegisterNode failed: %v", err)
	}
	if n, err := st.GetNode(nodeID); err != nil {
		t.Fatalf("GetNode failed: %v", err)
	} else if n.Status != "offline" {
		t.Fatalf("newly registered node should start offline before WSS connects, got status=%s", n.Status)
	}

	if _, err := st.AuthenticateNode(nodeID, secret); err != nil {
		t.Fatalf("AuthenticateNode failed: %v", err)
	}
	if _, err := st.AuthenticateNode(nodeID, "wrong-secret"); err == nil {
		t.Fatal("expected AuthenticateNode to reject wrong secret")
	}

	if err := st.UpdateNodeHeartbeat(nodeID, protocol.HeartbeatPayload{
		UptimeSec: 12345,
		CPUPct:    18.5,
		MemPct:    42.0,
		HasOokla:  true,
		WanIP:     "10.10.10.11",
		DirectIP:  "113.246.82.194",
	}); err != nil {
		t.Fatalf("UpdateNodeHeartbeat failed: %v", err)
	}

	if err := st.UpdateNodeEgress(nodeID, NodeEgress{
		PublicIP:      "113.246.82.194",
		PublicRegion:  "中国 · 湖南 长沙",
		PublicISP:     "中国电信",
		PublicISPCode: "ct",
		ProxyIP:       "103.149.248.62",
		ProxyRegion:   "中国香港",
		ProxyISP:      "Cloudflare",
		ProxyISPCode:  "os",
	}); err != nil {
		t.Fatalf("UpdateNodeEgress failed: %v", err)
	}

	res := protocol.SpeedtestResult{
		TaskID:       "tsk_unit_001",
		Status:       protocol.TaskSuccess,
		Engine:       protocol.EngineOokla,
		Interface:    "pppoe-wan",
		DownloadMbps: 940.5,
		UploadMbps:   115.2,
		PingMs:       8.4,
		JitterMs:     1.1,
		ISP:          "China Unicom",
		ServerName:   "Beijing 5G",
		CPUPeakPct:   36.0,
		DurationMs:   18200,
		RawJSON:      `{"type":"result"}`,
	}

	rec1, created1, err := st.SaveResult(nodeID, res)
	if err != nil || !created1 || rec1 == nil {
		t.Fatalf("SaveResult first insert failed: rec=%v created=%v err=%v", rec1, created1, err)
	}

	// Idempotent duplicate submission
	rec2, created2, err := st.SaveResult(nodeID, res)
	if err != nil || created2 || rec2.ID != rec1.ID {
		t.Fatalf("SaveResult duplicate should be idempotent: rec=%v created=%v err=%v", rec2, created2, err)
	}

	nodes, err := st.ListNodes()
	if err != nil || len(nodes) != 1 {
		t.Fatalf("ListNodes unexpected: len=%d err=%v", len(nodes), err)
	}
	if nodes[0].LatestResult == nil || nodes[0].LatestResult.DownloadMbps != 940.5 {
		t.Fatalf("expected LatestResult populated, got %+v", nodes[0].LatestResult)
	}
	if len(nodes[0].History) != 1 {
		t.Fatalf("expected 1 history point, got %d", len(nodes[0].History))
	}

	if err := st.DeleteNode(nodeID); err != nil {
		t.Fatalf("DeleteNode failed: %v", err)
	}
}
