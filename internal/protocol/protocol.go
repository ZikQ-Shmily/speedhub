package protocol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// WebSocket message types between Server and OpenWrt/Linux Agent.
const (
	TypeHeartbeat           = "evt.heartbeat"
	TypeSpeedtestStart      = "cmd.speedtest.start"
	TypeSpeedtestProgress   = "evt.speedtest.progress"
	TypeSpeedtestResult     = "evt.speedtest.result"
	TypeAgentUpdate         = "cmd.agent.update"
	TypeAgentUpdateProgress = "evt.agent.update_progress"
	TypeAck                 = "evt.ack"
)

// Supported speedtest engines.
const (
	EngineOokla      = "ookla"
	EngineHTTPDirect = "http_direct"
)

// Task status values.
const (
	TaskQueued  = "queued"
	TaskRunning = "running"
	TaskSuccess = "success"
	TaskFailed  = "failed"
	TaskTimeout = "timeout"
)

// Envelope is the top-level WebSocket JSON frame.
type Envelope struct {
	Type   string          `json:"type"`
	TaskID string          `json:"task_id,omitempty"`
	Ts     int64           `json:"ts,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// NetInterface represents a network interface discovered on OpenWrt.
type NetInterface struct {
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Status   string `json:"status"`
	PublicIP string `json:"public_ip,omitempty"`
}

// RegisterRequest is sent by a Linux / OpenWrt agent on first-time enrollment.
type RegisterRequest struct {
	EnrollmentToken string         `json:"enrollment_token"`
	Name            string         `json:"name"`
	GroupName       string         `json:"group_name"`
	OSType          string         `json:"os_type"` // "openwrt" | "linux"
	OSInfo          string         `json:"os_info"` // e.g. "OpenWrt 24.10.4" or "Ubuntu 24.04 LTS"
	Model           string         `json:"model"`
	Arch            string         `json:"arch"`
	GoArch          string         `json:"goarch,omitempty"`
	AgentVersion    string         `json:"agent_version"`
	AgentSHA256     string         `json:"agent_sha256,omitempty"`
	HasOokla        bool           `json:"has_ookla"`
	WanIP           string         `json:"wan_ip"`
	DirectIP        string         `json:"direct_ip,omitempty"`
	ProxyIP         string         `json:"proxy_ip,omitempty"`
	Interfaces      []NetInterface `json:"interfaces"`
}

// RegisterResponse returns persistent credentials to the OpenWrt agent.
type RegisterResponse struct {
	NodeID     string `json:"node_id"`
	NodeSecret string `json:"node_secret"`
}

// HeartbeatPayload carries periodic node telemetry from Agent -> Server.
type HeartbeatPayload struct {
	UptimeSec    int64          `json:"uptime_sec"`
	CPUPct       float64        `json:"cpu_pct"`
	MemPct       float64        `json:"mem_pct"`
	OSType       string         `json:"os_type,omitempty"`
	OSInfo       string         `json:"os_info,omitempty"`
	Model        string         `json:"model,omitempty"`
	Arch         string         `json:"arch,omitempty"`
	GoArch       string         `json:"goarch,omitempty"`
	AgentVersion string         `json:"agent_version,omitempty"`
	AgentSHA256  string         `json:"agent_sha256,omitempty"`
	HasOokla     bool           `json:"has_ookla"`
	WanIP        string         `json:"wan_ip,omitempty"`
	DirectIP     string         `json:"direct_ip,omitempty"`
	ProxyIP      string         `json:"proxy_ip,omitempty"`
	Interfaces   []NetInterface `json:"interfaces,omitempty"`
}

// SpeedtestCommand is sent from Server -> Agent to initiate a test.
// Every field is strictly validated against whitelists to prevent command injection.
type SpeedtestCommand struct {
	Engine     string `json:"engine"`                // "ookla" | "http_direct"
	Interface  string `json:"interface,omitempty"`   // Optional OpenWrt interface name, e.g. "pppoe-wan"
	ServerID   string `json:"server_id,omitempty"`   // Optional Ookla numeric server ID
	TimeoutSec int    `json:"timeout_sec,omitempty"` // 15..300 seconds
}

// SpeedtestProgress streams real-time progress from Agent -> Server.
type SpeedtestProgress struct {
	Phase       string  `json:"phase"` // "init" | "ping" | "download" | "upload"
	ProgressPct float64 `json:"progress_pct"`
	CurrentMbps float64 `json:"current_mbps"`
	PingMs      float64 `json:"ping_ms"`
	Message     string  `json:"message,omitempty"`
}

// SpeedtestResult is returned from Agent -> Server once a speedtest finishes.
type SpeedtestResult struct {
	TaskID         string  `json:"task_id"`
	Status         string  `json:"status"` // "success" | "failed" | "timeout"
	Engine         string  `json:"engine"`
	Interface      string  `json:"interface,omitempty"`
	DownloadMbps   float64 `json:"download_mbps"`
	UploadMbps     float64 `json:"upload_mbps"`
	PingMs         float64 `json:"ping_ms"`
	JitterMs       float64 `json:"jitter_ms"`
	PacketLoss     float64 `json:"packet_loss"`
	BytesRx        int64   `json:"bytes_rx"`
	BytesTx        int64   `json:"bytes_tx"`
	ExternalIP     string  `json:"external_ip,omitempty"`
	ISP            string  `json:"isp,omitempty"`
	ServerID       string  `json:"server_id,omitempty"`
	ServerName     string  `json:"server_name,omitempty"`
	ServerLocation string  `json:"server_location,omitempty"`
	ResultURL      string  `json:"result_url,omitempty"`
	CPUPeakPct     float64 `json:"cpu_peak_pct"`
	DurationMs     int64   `json:"duration_ms"`
	ErrorMsg       string  `json:"error_msg,omitempty"`
	RawJSON        string  `json:"raw_json,omitempty"`
	TestedAt       string  `json:"tested_at"`
}

// AgentUpdateCommand instructs an agent to safely download and replace itself from its trusted server.
type AgentUpdateCommand struct {
	TargetVersion  string `json:"target_version,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256"`
}

// AgentUpdateProgress streams remote OTA update progress from Agent -> Server.
type AgentUpdateProgress struct {
	Phase       string  `json:"phase"` // "downloading" | "verifying" | "replacing" | "restarting" | "failed"
	ProgressPct float64 `json:"progress_pct"`
	Message     string  `json:"message,omitempty"`
	ErrorMsg    string  `json:"error_msg,omitempty"`
}

// UIEvent is pushed from Server -> Web UI over Server-Sent Events (SSE).
type UIEvent struct {
	Event string `json:"event"`
	Data  any    `json:"data"`
}

var (
	reInterfaceName = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,32}$`)
	reServerID      = regexp.MustCompile(`^[0-9]{1,12}$`)
	reSHA256Hex     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Validate enforces a strict 64-char lowercase hex SHA-256 checksum on OTA update commands.
func (c *AgentUpdateCommand) Validate() error {
	c.ExpectedSHA256 = strings.ToLower(strings.TrimSpace(c.ExpectedSHA256))
	if !reSHA256Hex.MatchString(c.ExpectedSHA256) {
		return fmt.Errorf("invalid expected_sha256")
	}
	return nil
}

// Validate enforces strict anti-RCE allowlists on speedtest command parameters.
func (c *SpeedtestCommand) Validate() error {
	c.Engine = strings.TrimSpace(strings.ToLower(c.Engine))
	if c.Engine == "" {
		c.Engine = EngineOokla
	}
	if c.Engine != EngineOokla && c.Engine != EngineHTTPDirect {
		return fmt.Errorf("unsupported engine: %q", c.Engine)
	}

	c.Interface = strings.TrimSpace(c.Interface)
	if c.Interface == "auto" {
		c.Interface = ""
	}
	if c.Interface != "" && !reInterfaceName.MatchString(c.Interface) {
		return fmt.Errorf("invalid interface name: %q", c.Interface)
	}

	c.ServerID = strings.TrimSpace(c.ServerID)
	if c.ServerID != "" && !reServerID.MatchString(c.ServerID) {
		return fmt.Errorf("invalid server_id: %q", c.ServerID)
	}

	if c.TimeoutSec <= 0 {
		c.TimeoutSec = 90
	}
	if c.TimeoutSec < 15 || c.TimeoutSec > 300 {
		return fmt.Errorf("timeout_sec must be between 15 and 300")
	}
	return nil
}

// EncodeEnvelope marshals an Envelope with typed data.
func EncodeEnvelope(msgType, taskID string, ts int64, payload any) ([]byte, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	return json.Marshal(Envelope{
		Type:   msgType,
		TaskID: taskID,
		Ts:     ts,
		Data:   raw,
	})
}
