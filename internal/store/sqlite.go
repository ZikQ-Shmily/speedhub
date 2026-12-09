package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"openwrt-speedhub/internal/protocol"

	_ "modernc.org/sqlite"
)

// Store manages SQLite persistence for OpenWrt SpeedHub.
type Store struct {
	db *sql.DB
}

// EnrollmentToken represents an admin-rotatable token used by new OpenWrt nodes to register.
type EnrollmentToken struct {
	ID           string `json:"id"`
	Token        string `json:"token"`
	Label        string `json:"label"`
	DefaultGroup string `json:"default_group"`
	CreatedAt    string `json:"created_at"`
}

// SpeedPoint is a compact point for overview trend charts.
type SpeedPoint struct {
	TestedAt     string  `json:"tested_at"`
	DownloadMbps float64 `json:"download_mbps"`
	UploadMbps   float64 `json:"upload_mbps"`
	PingMs       float64 `json:"ping_ms"`
}

// Node represents a registered Linux or OpenWrt host.
type Node struct {
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	GroupName       string                  `json:"group_name"`
	Status          string                  `json:"status"`
	OSType          string                  `json:"os_type"`
	OSInfo          string                  `json:"os_info"`
	Model           string                  `json:"model"`
	Arch            string                  `json:"arch"`
	GoArch          string                  `json:"goarch"`
	AgentVersion    string                  `json:"agent_version"`
	AgentSHA256     string                  `json:"agent_sha256"`
	UpdateAvailable bool                    `json:"update_available"`
	LatestSHA256    string                  `json:"latest_sha256,omitempty"`
	HasOokla        bool                    `json:"has_ookla"`
	WanIP           string                  `json:"wan_ip"`
	ISP             string                  `json:"isp"`
	PublicIP        string                  `json:"public_ip"`
	PublicRegion    string                  `json:"public_region"`
	PublicISP       string                  `json:"public_isp"`
	PublicISPCode   string                  `json:"public_isp_code"`
	ProxyIP         string                  `json:"proxy_ip"`
	ProxyRegion     string                  `json:"proxy_region"`
	ProxyISP        string                  `json:"proxy_isp"`
	ProxyISPCode    string                  `json:"proxy_isp_code"`
	EgressUpdatedAt string                  `json:"egress_updated_at"`
	Interfaces      []protocol.NetInterface `json:"interfaces"`
	UptimeSec       int64                   `json:"uptime_sec"`
	CPUPct          float64                 `json:"cpu_pct"`
	MemPct          float64                 `json:"mem_pct"`
	LastSeenAt      string                  `json:"last_seen_at"`
	CreatedAt       string                  `json:"created_at"`
	LatestResult    *ResultRecord           `json:"latest_result,omitempty"`
	History         []SpeedPoint            `json:"history,omitempty"`
}

// NodeEgress holds resolved primary (direct) and optional secondary (proxy/peer) public egress info.
type NodeEgress struct {
	PublicIP      string `json:"public_ip"`
	PublicRegion  string `json:"public_region"`
	PublicISP     string `json:"public_isp"`
	PublicISPCode string `json:"public_isp_code"`
	ProxyIP       string `json:"proxy_ip"`
	ProxyRegion   string `json:"proxy_region"`
	ProxyISP      string `json:"proxy_isp"`
	ProxyISPCode  string `json:"proxy_isp_code"`
	UpdatedAt     string `json:"egress_updated_at"`
}

// TaskRecord represents a dispatched speedtest task.
type TaskRecord struct {
	ID            string `json:"id"`
	BatchID       string `json:"batch_id"`
	NodeID        string `json:"node_id"`
	Engine        string `json:"engine"`
	InterfaceName string `json:"interface"`
	ServerID      string `json:"server_id"`
	Status        string `json:"status"`
	CreatedAt     string `json:"created_at"`
	StartedAt     string `json:"started_at"`
	FinishedAt    string `json:"finished_at"`
}

// ResultRecord represents a returned speedtest measurement stored in SQLite.
type ResultRecord struct {
	ID             string  `json:"id"`
	TaskID         string  `json:"task_id"`
	NodeID         string  `json:"node_id"`
	NodeName       string  `json:"node_name"`
	Status         string  `json:"status"`
	Engine         string  `json:"engine"`
	InterfaceName  string  `json:"interface"`
	DownloadMbps   float64 `json:"download_mbps"`
	UploadMbps     float64 `json:"upload_mbps"`
	PingMs         float64 `json:"ping_ms"`
	JitterMs       float64 `json:"jitter_ms"`
	PacketLoss     float64 `json:"packet_loss"`
	BytesRx        int64   `json:"bytes_rx"`
	BytesTx        int64   `json:"bytes_tx"`
	ExternalIP     string  `json:"external_ip"`
	ISP            string  `json:"isp"`
	ServerID       string  `json:"server_id"`
	ServerName     string  `json:"server_name"`
	ServerLocation string  `json:"server_location"`
	ResultURL      string  `json:"result_url"`
	CPUPeakPct     float64 `json:"cpu_peak_pct"`
	DurationMs     int64   `json:"duration_ms"`
	ErrorMsg       string  `json:"error_msg,omitempty"`
	RawJSON        string  `json:"raw_json,omitempty"`
	TestedAt       string  `json:"tested_at"`
}

// Open initializes SQLite with WAL mode and runs schema migrations.
func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single writer pool prevents SQLITE_BUSY under concurrent heartbeats/results.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("exec pragma %s: %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	if _, err := s.EnsureDefaultEnrollmentToken(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ensure enrollment token: %w", err)
	}
	return s, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS enrollment_tokens (
	id TEXT PRIMARY KEY,
	token TEXT NOT NULL UNIQUE,
	label TEXT NOT NULL DEFAULT '默认接入令牌',
	default_group TEXT NOT NULL DEFAULT '默认分组',
	revoked INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS nodes (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	group_name TEXT NOT NULL DEFAULT '默认分组',
	secret_hash TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'offline',
	os_type TEXT NOT NULL DEFAULT 'linux',
	os_info TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	arch TEXT NOT NULL DEFAULT '',
	agent_ver TEXT NOT NULL DEFAULT '',
	has_ookla INTEGER NOT NULL DEFAULT 0,
	wan_ip TEXT NOT NULL DEFAULT '',
	isp TEXT NOT NULL DEFAULT '',
	interfaces_json TEXT NOT NULL DEFAULT '[]',
	uptime_sec INTEGER NOT NULL DEFAULT 0,
	cpu_pct REAL NOT NULL DEFAULT 0,
	mem_pct REAL NOT NULL DEFAULT 0,
	last_seen_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS speedtest_tasks (
	id TEXT PRIMARY KEY,
	batch_id TEXT NOT NULL DEFAULT '',
	node_id TEXT NOT NULL,
	engine TEXT NOT NULL,
	interface_name TEXT NOT NULL DEFAULT '',
	server_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	created_at TEXT NOT NULL,
	started_at TEXT NOT NULL DEFAULT '',
	finished_at TEXT NOT NULL DEFAULT '',
	FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS speedtest_results (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL UNIQUE,
	node_id TEXT NOT NULL,
	status TEXT NOT NULL,
	engine TEXT NOT NULL,
	interface_name TEXT NOT NULL DEFAULT '',
	download_mbps REAL NOT NULL DEFAULT 0,
	upload_mbps REAL NOT NULL DEFAULT 0,
	ping_ms REAL NOT NULL DEFAULT 0,
	jitter_ms REAL NOT NULL DEFAULT 0,
	packet_loss REAL NOT NULL DEFAULT 0,
	bytes_rx INTEGER NOT NULL DEFAULT 0,
	bytes_tx INTEGER NOT NULL DEFAULT 0,
	external_ip TEXT NOT NULL DEFAULT '',
	isp TEXT NOT NULL DEFAULT '',
	server_id TEXT NOT NULL DEFAULT '',
	server_name TEXT NOT NULL DEFAULT '',
	server_location TEXT NOT NULL DEFAULT '',
	result_url TEXT NOT NULL DEFAULT '',
	cpu_peak_pct REAL NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	error_msg TEXT NOT NULL DEFAULT '',
	raw_json TEXT NOT NULL DEFAULT '',
	tested_at TEXT NOT NULL,
	FOREIGN KEY (node_id) REFERENCES nodes(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_tasks_node ON speedtest_tasks(node_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_results_node_time ON speedtest_results(node_id, tested_at DESC);
CREATE INDEX IF NOT EXISTS idx_results_time ON speedtest_results(tested_at DESC);
`
	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}
	// Safe idempotent column additions for existing VPS databases
	extraCols := []string{
		"public_ip",
		"public_region",
		"public_isp",
		"public_isp_code",
		"proxy_ip",
		"proxy_region",
		"proxy_isp",
		"proxy_isp_code",
		"egress_updated_at",
		"agent_sha256",
		"goarch",
	}
	existing := make(map[string]bool)
	rows, err := s.db.Query(`PRAGMA table_info(nodes)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			existing[name] = true
		}
	}
	_ = rows.Close()

	for _, col := range extraCols {
		if !existing[col] {
			if _, err := s.db.Exec(`ALTER TABLE nodes ADD COLUMN ` + col + ` TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	return nil
}

// RandomHex generates a cryptographically random hex string of n bytes.
func RandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// HashSecret computes a SHA-256 hex digest of a secret.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// EnsureDefaultEnrollmentToken returns the active enrollment token or creates one.
func (s *Store) EnsureDefaultEnrollmentToken() (*EnrollmentToken, error) {
	var t EnrollmentToken
	err := s.db.QueryRow(`
		SELECT id, token, label, default_group, created_at
		FROM enrollment_tokens WHERE revoked = 0 ORDER BY created_at DESC LIMIT 1
	`).Scan(&t.ID, &t.Token, &t.Label, &t.DefaultGroup, &t.CreatedAt)
	if err == nil {
		return &t, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return s.RotateEnrollmentToken("默认接入令牌", "默认分组")
}

// RotateEnrollmentToken revokes old enrollment tokens and issues a fresh one.
func (s *Store) RotateEnrollmentToken(label, defaultGroup string) (*EnrollmentToken, error) {
	if strings.TrimSpace(label) == "" {
		label = "默认接入令牌"
	}
	if strings.TrimSpace(defaultGroup) == "" {
		defaultGroup = "默认分组"
	}
	if _, err := s.db.Exec(`UPDATE enrollment_tokens SET revoked = 1 WHERE revoked = 0`); err != nil {
		return nil, err
	}
	tok := &EnrollmentToken{
		ID:           "etk_" + RandomHex(6),
		Token:        "enr_" + RandomHex(16),
		Label:        label,
		DefaultGroup: defaultGroup,
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	_, err := s.db.Exec(`
		INSERT INTO enrollment_tokens (id, token, label, default_group, revoked, created_at)
		VALUES (?, ?, ?, ?, 0, ?)
	`, tok.ID, tok.Token, tok.Label, tok.DefaultGroup, tok.CreatedAt)
	if err != nil {
		return nil, err
	}
	return tok, nil
}

// ValidateEnrollmentToken checks whether a token is active and returns its metadata.
func (s *Store) ValidateEnrollmentToken(token string) (*EnrollmentToken, error) {
	var t EnrollmentToken
	err := s.db.QueryRow(`
		SELECT id, token, label, default_group, created_at
		FROM enrollment_tokens WHERE token = ? AND revoked = 0
	`, strings.TrimSpace(token)).Scan(&t.ID, &t.Token, &t.Label, &t.DefaultGroup, &t.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// RegisterNode creates a new Linux/OpenWrt node entry and returns node_id and plaintext node_secret.
func (s *Store) RegisterNode(req protocol.RegisterRequest, defaultGroup string) (string, string, error) {
	nodeID := "node_" + RandomHex(6)
	secret := "sec_" + RandomHex(24)
	secretHash := HashSecret(secret)

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "Node-" + nodeID[len(nodeID)-4:]
	}
	groupName := strings.TrimSpace(req.GroupName)
	if groupName == "" {
		groupName = defaultGroup
	}
	if groupName == "" {
		groupName = "默认分组"
	}
	osType := strings.TrimSpace(strings.ToLower(req.OSType))
	if osType != "openwrt" && osType != "linux" {
		if strings.Contains(strings.ToLower(req.OSInfo), "openwrt") {
			osType = "openwrt"
		} else {
			osType = "linux"
		}
	}
	ifJSON, _ := json.Marshal(req.Interfaces)
	if len(ifJSON) == 0 || string(ifJSON) == "null" {
		ifJSON = []byte("[]")
	}

	now := time.Now().UTC().Format(time.RFC3339)
	hasOokla := 0
	if req.HasOokla {
		hasOokla = 1
	}

	_, err := s.db.Exec(`
		INSERT INTO nodes (
			id, name, group_name, secret_hash, status, os_type, os_info, model, arch, goarch,
			agent_ver, agent_sha256, has_ookla, wan_ip, isp, interfaces_json, last_seen_at, created_at
		) VALUES (?, ?, ?, ?, 'offline', ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?)
	`, nodeID, name, groupName, secretHash, osType, req.OSInfo, req.Model, req.Arch, req.GoArch,
		req.AgentVersion, req.AgentSHA256, hasOokla, req.WanIP, string(ifJSON), now, now)
	if err != nil {
		return "", "", err
	}
	return nodeID, secret, nil
}

// UpdateNodeEgress persists resolved direct and optional proxy public egress metadata.
func (s *Store) UpdateNodeEgress(nodeID string, eg NodeEgress) error {
	if eg.UpdatedAt == "" {
		eg.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.Exec(`
		UPDATE nodes SET
			public_ip = ?,
			public_region = ?,
			public_isp = ?,
			public_isp_code = ?,
			proxy_ip = ?,
			proxy_region = ?,
			proxy_isp = ?,
			proxy_isp_code = ?,
			egress_updated_at = ?
		WHERE id = ?
	`, eg.PublicIP, eg.PublicRegion, eg.PublicISP, eg.PublicISPCode,
		eg.ProxyIP, eg.ProxyRegion, eg.ProxyISP, eg.ProxyISPCode, eg.UpdatedAt, nodeID)
	return err
}

// AuthenticateNode verifies node_id + node_secret and returns the Node.
func (s *Store) AuthenticateNode(nodeID, secret string) (*Node, error) {
	var secretHash string
	var n Node
	var ifJSON string
	var hasOokla int
	err := s.db.QueryRow(`
		SELECT id, name, group_name, secret_hash, status, os_type, os_info, model, arch,
		       agent_ver, has_ookla, wan_ip, isp, interfaces_json, uptime_sec, cpu_pct, mem_pct,
		       last_seen_at, created_at
		FROM nodes WHERE id = ?
	`, strings.TrimSpace(nodeID)).Scan(
		&n.ID, &n.Name, &n.GroupName, &secretHash, &n.Status, &n.OSType, &n.OSInfo, &n.Model, &n.Arch,
		&n.AgentVersion, &hasOokla, &n.WanIP, &n.ISP, &ifJSON, &n.UptimeSec, &n.CPUPct, &n.MemPct,
		&n.LastSeenAt, &n.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if secretHash != HashSecret(strings.TrimSpace(secret)) {
		return nil, errors.New("invalid node credentials")
	}
	n.HasOokla = hasOokla == 1
	_ = json.Unmarshal([]byte(ifJSON), &n.Interfaces)
	if n.Interfaces == nil {
		n.Interfaces = []protocol.NetInterface{}
	}
	return &n, nil
}

// MarkAllNodesOffline resets all node statuses to offline on server boot.
func (s *Store) MarkAllNodesOffline() error {
	_, err := s.db.Exec(`UPDATE nodes SET status = 'offline'`)
	return err
}

// SetNodeStatus updates a single node's online/offline status.
func (s *Store) SetNodeStatus(nodeID, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if status == "online" {
		_, err := s.db.Exec(`UPDATE nodes SET status = ?, last_seen_at = ? WHERE id = ?`, status, now, nodeID)
		return err
	}
	_, err := s.db.Exec(`UPDATE nodes SET status = ? WHERE id = ?`, status, nodeID)
	return err
}

// UpdateNodeHeartbeat persists periodic telemetry from an agent.
func (s *Store) UpdateNodeHeartbeat(nodeID string, hb protocol.HeartbeatPayload) error {
	now := time.Now().UTC().Format(time.RFC3339)
	hasOokla := 0
	if hb.HasOokla {
		hasOokla = 1
	}

	var ifJSON string
	if hb.Interfaces != nil {
		b, _ := json.Marshal(hb.Interfaces)
		ifJSON = string(b)
	}

	_, err := s.db.Exec(`
		UPDATE nodes SET
			status = 'online',
			uptime_sec = ?,
			cpu_pct = ?,
			mem_pct = ?,
			has_ookla = ?,
			os_type = CASE WHEN ? != '' THEN ? ELSE os_type END,
			os_info = CASE WHEN ? != '' THEN ? ELSE os_info END,
			model = CASE WHEN ? != '' THEN ? ELSE model END,
			arch = CASE WHEN ? != '' THEN ? ELSE arch END,
			goarch = CASE WHEN ? != '' THEN ? ELSE goarch END,
			agent_ver = CASE WHEN ? != '' THEN ? ELSE agent_ver END,
			agent_sha256 = CASE WHEN ? != '' THEN ? ELSE agent_sha256 END,
			wan_ip = CASE WHEN ? != '' THEN ? ELSE wan_ip END,
			interfaces_json = CASE WHEN ? != '' THEN ? ELSE interfaces_json END,
			last_seen_at = ?
		WHERE id = ?
	`,
		hb.UptimeSec, hb.CPUPct, hb.MemPct, hasOokla,
		hb.OSType, hb.OSType,
		hb.OSInfo, hb.OSInfo,
		hb.Model, hb.Model,
		hb.Arch, hb.Arch,
		hb.GoArch, hb.GoArch,
		hb.AgentVersion, hb.AgentVersion,
		hb.AgentSHA256, hb.AgentSHA256,
		hb.WanIP, hb.WanIP,
		ifJSON, ifJSON,
		now, nodeID,
	)
	return err
}

// UpdateNodeMeta allows admins to rename a node or move it to another group.
func (s *Store) UpdateNodeMeta(nodeID, name, groupName string) error {
	name = strings.TrimSpace(name)
	groupName = strings.TrimSpace(groupName)
	if name == "" {
		return errors.New("node name cannot be empty")
	}
	if groupName == "" {
		groupName = "默认分组"
	}
	res, err := s.db.Exec(`UPDATE nodes SET name = ?, group_name = ? WHERE id = ?`, name, groupName, nodeID)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteNode deletes a node and its cascading tasks/results.
func (s *Store) DeleteNode(nodeID string) error {
	res, err := s.db.Exec(`DELETE FROM nodes WHERE id = ?`, nodeID)
	if err != nil {
		return err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// GetNode fetches a single node by ID.
func (s *Store) GetNode(nodeID string) (*Node, error) {
	var n Node
	var ifJSON string
	var hasOokla int
	err := s.db.QueryRow(`
		SELECT id, name, group_name, status, os_type, os_info, model, arch, goarch, agent_ver, agent_sha256,
		       has_ookla, wan_ip, isp, public_ip, public_region, public_isp, public_isp_code,
		       proxy_ip, proxy_region, proxy_isp, proxy_isp_code, egress_updated_at,
		       interfaces_json, uptime_sec, cpu_pct, mem_pct, last_seen_at, created_at
		FROM nodes WHERE id = ?
	`, nodeID).Scan(
		&n.ID, &n.Name, &n.GroupName, &n.Status, &n.OSType, &n.OSInfo, &n.Model, &n.Arch, &n.GoArch, &n.AgentVersion, &n.AgentSHA256,
		&hasOokla, &n.WanIP, &n.ISP, &n.PublicIP, &n.PublicRegion, &n.PublicISP, &n.PublicISPCode,
		&n.ProxyIP, &n.ProxyRegion, &n.ProxyISP, &n.ProxyISPCode, &n.EgressUpdatedAt,
		&ifJSON, &n.UptimeSec, &n.CPUPct, &n.MemPct, &n.LastSeenAt, &n.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	n.HasOokla = hasOokla == 1
	_ = json.Unmarshal([]byte(ifJSON), &n.Interfaces)
	if n.Interfaces == nil {
		n.Interfaces = []protocol.NetInterface{}
	}
	return &n, nil
}

// ListNodes returns all nodes enriched with latest speedtest result and recent chart points.
func (s *Store) ListNodes() ([]Node, error) {
	rows, err := s.db.Query(`
		SELECT id, name, group_name, status, os_type, os_info, model, arch, goarch, agent_ver, agent_sha256,
		       has_ookla, wan_ip, isp, public_ip, public_region, public_isp, public_isp_code,
		       proxy_ip, proxy_region, proxy_isp, proxy_isp_code, egress_updated_at,
		       interfaces_json, uptime_sec, cpu_pct, mem_pct, last_seen_at, created_at
		FROM nodes
		ORDER BY CASE WHEN status = 'online' THEN 0 ELSE 1 END, created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	nodes := make([]Node, 0)
	for rows.Next() {
		var n Node
		var ifJSON string
		var hasOokla int
		if err := rows.Scan(
			&n.ID, &n.Name, &n.GroupName, &n.Status, &n.OSType, &n.OSInfo, &n.Model, &n.Arch, &n.GoArch, &n.AgentVersion, &n.AgentSHA256,
			&hasOokla, &n.WanIP, &n.ISP, &n.PublicIP, &n.PublicRegion, &n.PublicISP, &n.PublicISPCode,
			&n.ProxyIP, &n.ProxyRegion, &n.ProxyISP, &n.ProxyISPCode, &n.EgressUpdatedAt,
			&ifJSON, &n.UptimeSec, &n.CPUPct, &n.MemPct, &n.LastSeenAt, &n.CreatedAt,
		); err != nil {
			return nil, err
		}
		n.HasOokla = hasOokla == 1
		_ = json.Unmarshal([]byte(ifJSON), &n.Interfaces)
		if n.Interfaces == nil {
			n.Interfaces = []protocol.NetInterface{}
		}
		nodes = append(nodes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range nodes {
		latest, err := s.getLatestNodeResult(nodes[i].ID, nodes[i].Name)
		if err == nil && latest != nil {
			nodes[i].LatestResult = latest
		}
		hist, err := s.getNodeHistory(nodes[i].ID, 12)
		if err == nil {
			nodes[i].History = hist
		}
	}
	return nodes, nil
}

func (s *Store) getLatestNodeResult(nodeID, nodeName string) (*ResultRecord, error) {
	var r ResultRecord
	err := s.db.QueryRow(`
		SELECT id, task_id, node_id, status, engine, interface_name,
		       download_mbps, upload_mbps, ping_ms, jitter_ms, packet_loss,
		       bytes_rx, bytes_tx, external_ip, isp, server_id, server_name,
		       server_location, result_url, cpu_peak_pct, duration_ms, error_msg, tested_at
		FROM speedtest_results
		WHERE node_id = ?
		ORDER BY tested_at DESC
		LIMIT 1
	`, nodeID).Scan(
		&r.ID, &r.TaskID, &r.NodeID, &r.Status, &r.Engine, &r.InterfaceName,
		&r.DownloadMbps, &r.UploadMbps, &r.PingMs, &r.JitterMs, &r.PacketLoss,
		&r.BytesRx, &r.BytesTx, &r.ExternalIP, &r.ISP, &r.ServerID, &r.ServerName,
		&r.ServerLocation, &r.ResultURL, &r.CPUPeakPct, &r.DurationMs, &r.ErrorMsg, &r.TestedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.NodeName = nodeName
	return &r, nil
}

func (s *Store) getNodeHistory(nodeID string, limit int) ([]SpeedPoint, error) {
	rows, err := s.db.Query(`
		SELECT tested_at, download_mbps, upload_mbps, ping_ms
		FROM speedtest_results
		WHERE node_id = ? AND status = 'success'
		ORDER BY tested_at DESC
		LIMIT ?
	`, nodeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	pts := make([]SpeedPoint, 0)
	for rows.Next() {
		var p SpeedPoint
		if err := rows.Scan(&p.TestedAt, &p.DownloadMbps, &p.UploadMbps, &p.PingMs); err != nil {
			return nil, err
		}
		pts = append(pts, p)
	}
	// Reverse to chronological order (oldest -> newest)
	for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
		pts[i], pts[j] = pts[j], pts[i]
	}
	return pts, rows.Err()
}

// CreateTask inserts a new speedtest task record.
func (s *Store) CreateTask(task TaskRecord) error {
	_, err := s.db.Exec(`
		INSERT INTO speedtest_tasks (id, batch_id, node_id, engine, interface_name, server_id, status, created_at, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, task.ID, task.BatchID, task.NodeID, task.Engine, task.InterfaceName, task.ServerID, task.Status, task.CreatedAt, task.StartedAt, task.FinishedAt)
	return err
}

// UpdateTaskStatus transitions a task's status and timestamps.
func (s *Store) UpdateTaskStatus(taskID, status string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if status == protocol.TaskRunning {
		_, err := s.db.Exec(`UPDATE speedtest_tasks SET status = ?, started_at = ? WHERE id = ?`, status, now, taskID)
		return err
	}
	_, err := s.db.Exec(`UPDATE speedtest_tasks SET status = ?, finished_at = ? WHERE id = ?`, status, now, taskID)
	return err
}

// SaveResult persists an agent speedtest result idempotently and updates the node's ISP/WAN IP.
func (s *Store) SaveResult(nodeID string, res protocol.SpeedtestResult) (*ResultRecord, bool, error) {
	if res.TestedAt == "" {
		res.TestedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if res.Status == "" {
		res.Status = protocol.TaskSuccess
	}

	// Idempotency check (in case agent reports via both WSS and HTTP retry)
	var existingID string
	err := s.db.QueryRow(`SELECT id FROM speedtest_results WHERE task_id = ?`, res.TaskID).Scan(&existingID)
	if err == nil && existingID != "" {
		rec, getErr := s.GetResultByID(existingID)
		return rec, false, getErr
	}

	recID := "res_" + RandomHex(6)
	_, err = s.db.Exec(`
		INSERT INTO speedtest_results (
			id, task_id, node_id, status, engine, interface_name,
			download_mbps, upload_mbps, ping_ms, jitter_ms, packet_loss,
			bytes_rx, bytes_tx, external_ip, isp, server_id, server_name,
			server_location, result_url, cpu_peak_pct, duration_ms, error_msg, raw_json, tested_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		recID, res.TaskID, nodeID, res.Status, res.Engine, res.Interface,
		res.DownloadMbps, res.UploadMbps, res.PingMs, res.JitterMs, res.PacketLoss,
		res.BytesRx, res.BytesTx, res.ExternalIP, res.ISP, res.ServerID, res.ServerName,
		res.ServerLocation, res.ResultURL, res.CPUPeakPct, res.DurationMs, res.ErrorMsg, res.RawJSON, res.TestedAt,
	)
	if err != nil {
		return nil, false, err
	}

	_ = s.UpdateTaskStatus(res.TaskID, res.Status)

	if res.ExternalIP != "" || res.ISP != "" {
		_, _ = s.db.Exec(`
			UPDATE nodes SET
				wan_ip = CASE WHEN ? != '' THEN ? ELSE wan_ip END,
				isp = CASE WHEN ? != '' THEN ? ELSE isp END
			WHERE id = ?
		`, res.ExternalIP, res.ExternalIP, res.ISP, res.ISP, nodeID)
	}

	rec, err := s.GetResultByID(recID)
	return rec, true, err
}

// ListResults fetches recent speedtest results across all nodes or a single node (without raw_json for compact payload).
func (s *Store) ListResults(nodeID string, limit int) ([]ResultRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(nodeID) != "" {
		rows, err = s.db.Query(`
			SELECT r.id, r.task_id, r.node_id, COALESCE(n.name, r.node_id), r.status, r.engine, r.interface_name,
			       r.download_mbps, r.upload_mbps, r.ping_ms, r.jitter_ms, r.packet_loss,
			       r.bytes_rx, r.bytes_tx, r.external_ip, r.isp, r.server_id, r.server_name,
			       r.server_location, r.result_url, r.cpu_peak_pct, r.duration_ms, r.error_msg, r.tested_at
			FROM speedtest_results r
			LEFT JOIN nodes n ON n.id = r.node_id
			WHERE r.node_id = ?
			ORDER BY r.tested_at DESC
			LIMIT ?
		`, nodeID, limit)
	} else {
		rows, err = s.db.Query(`
			SELECT r.id, r.task_id, r.node_id, COALESCE(n.name, r.node_id), r.status, r.engine, r.interface_name,
			       r.download_mbps, r.upload_mbps, r.ping_ms, r.jitter_ms, r.packet_loss,
			       r.bytes_rx, r.bytes_tx, r.external_ip, r.isp, r.server_id, r.server_name,
			       r.server_location, r.result_url, r.cpu_peak_pct, r.duration_ms, r.error_msg, r.tested_at
			FROM speedtest_results r
			LEFT JOIN nodes n ON n.id = r.node_id
			ORDER BY r.tested_at DESC
			LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]ResultRecord, 0)
	for rows.Next() {
		var r ResultRecord
		if err := rows.Scan(
			&r.ID, &r.TaskID, &r.NodeID, &r.NodeName, &r.Status, &r.Engine, &r.InterfaceName,
			&r.DownloadMbps, &r.UploadMbps, &r.PingMs, &r.JitterMs, &r.PacketLoss,
			&r.BytesRx, &r.BytesTx, &r.ExternalIP, &r.ISP, &r.ServerID, &r.ServerName,
			&r.ServerLocation, &r.ResultURL, &r.CPUPeakPct, &r.DurationMs, &r.ErrorMsg, &r.TestedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// GetResultByID returns a single speedtest result including raw_json.
func (s *Store) GetResultByID(id string) (*ResultRecord, error) {
	var r ResultRecord
	err := s.db.QueryRow(`
		SELECT r.id, r.task_id, r.node_id, COALESCE(n.name, r.node_id), r.status, r.engine, r.interface_name,
		       r.download_mbps, r.upload_mbps, r.ping_ms, r.jitter_ms, r.packet_loss,
		       r.bytes_rx, r.bytes_tx, r.external_ip, r.isp, r.server_id, r.server_name,
		       r.server_location, r.result_url, r.cpu_peak_pct, r.duration_ms, r.error_msg, r.raw_json, r.tested_at
		FROM speedtest_results r
		LEFT JOIN nodes n ON n.id = r.node_id
		WHERE r.id = ?
	`, id).Scan(
		&r.ID, &r.TaskID, &r.NodeID, &r.NodeName, &r.Status, &r.Engine, &r.InterfaceName,
		&r.DownloadMbps, &r.UploadMbps, &r.PingMs, &r.JitterMs, &r.PacketLoss,
		&r.BytesRx, &r.BytesTx, &r.ExternalIP, &r.ISP, &r.ServerID, &r.ServerName,
		&r.ServerLocation, &r.ResultURL, &r.CPUPeakPct, &r.DurationMs, &r.ErrorMsg, &r.RawJSON, &r.TestedAt,
	)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// CleanupOldResults removes speedtest results older than retentionDays.
func (s *Store) CleanupOldResults(retentionDays int) error {
	if retentionDays <= 0 {
		return nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays).Format(time.RFC3339)
	if _, err := s.db.Exec(`DELETE FROM speedtest_results WHERE tested_at < ?`, cutoff); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM speedtest_tasks WHERE created_at < ?`, cutoff)
	return err
}
