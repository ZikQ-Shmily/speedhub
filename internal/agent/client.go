package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"openwrt-speedhub/internal/protocol"

	"github.com/gorilla/websocket"
)

const (
	OpenWrtConfigPath = "/etc/config/speedhub-agent"
	LinuxConfigPath   = "/etc/speedhub/agent.conf"
	queueDir          = "/tmp/speedhub-agent-queue"
)

// DefaultConfigPath selects the conventional config file location for OpenWrt or general Linux.
func DefaultConfigPath() string {
	if IsOpenWrt() {
		return OpenWrtConfigPath
	}
	return LinuxConfigPath
}

// Config holds persisted agent configuration (supports both OpenWrt UCI and Linux key=value formats).
type Config struct {
	Server       string
	NodeID       string
	NodeSecret   string
	Name         string
	GroupName    string
	HeartbeatSec int
}

// LoadConfig parses either OpenWrt UCI ("option key 'val'") or standard Linux ("key=val") config files.
func LoadConfig(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	cfg := &Config{HeartbeatSec: 30}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "config ") {
			continue
		}

		var key, val string
		if strings.HasPrefix(line, "option ") {
			rest := strings.TrimSpace(strings.TrimPrefix(line, "option "))
			parts := strings.SplitN(rest, " ", 2)
			if len(parts) != 2 {
				continue
			}
			key = strings.TrimSpace(parts[0])
			val = strings.Trim(strings.TrimSpace(parts[1]), `"'`)
		} else if idx := strings.IndexByte(line, '='); idx > 0 {
			key = strings.TrimSpace(line[:idx])
			val = strings.Trim(strings.TrimSpace(line[idx+1:]), `"'`)
		} else {
			continue
		}

		switch key {
		case "server":
			cfg.Server = val
		case "node_id":
			cfg.NodeID = val
		case "node_secret":
			cfg.NodeSecret = val
		case "name":
			cfg.Name = val
		case "group_name":
			cfg.GroupName = val
		}
	}
	if cfg.Server == "" || cfg.NodeID == "" || cfg.NodeSecret == "" {
		return nil, fmt.Errorf("incomplete config in %s (missing server/node_id/node_secret)", path)
	}
	return cfg, scanner.Err()
}

// SaveConfig persists configuration in OpenWrt UCI format (under /etc/config/) or Linux key=value format.
func SaveConfig(path string, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	var content string
	if strings.HasPrefix(path, "/etc/config/") {
		clean := func(s string) string { return strings.ReplaceAll(s, "'", "") }
		content = fmt.Sprintf(`config agent 'main'
	option enabled '1'
	option server '%s'
	option node_id '%s'
	option node_secret '%s'
	option name '%s'
	option group_name '%s'
`, clean(cfg.Server), clean(cfg.NodeID), clean(cfg.NodeSecret), clean(cfg.Name), clean(cfg.GroupName))
	} else {
		clean := func(s string) string { return strings.ReplaceAll(s, "\n", "") }
		content = fmt.Sprintf(`# SpeedHub Agent Configuration
server=%s
node_id=%s
node_secret=%s
name=%s
group_name=%s
`, clean(cfg.Server), clean(cfg.NodeID), clean(cfg.NodeSecret), clean(cfg.Name), clean(cfg.GroupName))
	}

	return os.WriteFile(path, []byte(content), 0o600)
}

func toHTTPBase(serverURL string) string {
	s := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	if strings.HasPrefix(s, "wss://") {
		return "https://" + strings.TrimPrefix(s, "wss://")
	}
	if strings.HasPrefix(s, "ws://") {
		return "http://" + strings.TrimPrefix(s, "ws://")
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		return "https://" + s
	}
	return s
}

func toWSURL(serverURL string) string {
	base := toHTTPBase(serverURL)
	if strings.HasPrefix(base, "https://") {
		return "wss://" + strings.TrimPrefix(base, "https://") + "/ws/agent"
	}
	return "ws://" + strings.TrimPrefix(base, "http://") + "/ws/agent"
}

// Enroll registers this Linux or OpenWrt host with the management server and saves credentials.
func Enroll(configPath, serverURL, token, name, groupName string) error {
	httpBase := toHTTPBase(serverURL)
	ifaces := DiscoverInterfaces()
	wanIP := ""
	if len(ifaces) > 0 {
		wanIP = ifaces[0].IP
	}
	_, hasOokla := DetectOokla()
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 10*time.Second)
	egress := ProbeAllEgress(probeCtx, ifaces)
	probeCancel()
	for i := range ifaces {
		if pub := egress.IfacePublicIPs[ifaces[i].Name]; pub != "" {
			ifaces[i].PublicIP = pub
		}
	}

	reqBody := protocol.RegisterRequest{
		EnrollmentToken: token,
		Name:            name,
		GroupName:       groupName,
		OSType:          ReadOSType(),
		OSInfo:          ReadOSInfo(),
		Model:           ReadModel(),
		Arch:            ReadArch(),
		GoArch:          SelfGoArch(),
		AgentVersion:    AgentVersion,
		AgentSHA256:     SelfSHA256(),
		HasOokla:        hasOokla,
		WanIP:           wanIP,
		DirectIP:        egress.DirectIP,
		ProxyIP:         egress.ProxyIP,
		Interfaces:      ifaces,
	}
	raw, _ := json.Marshal(reqBody)

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Post(httpBase+"/api/v1/agent/register", "application/json", bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("connect management server failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("enroll failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var regResp protocol.RegisterResponse
	if err := json.Unmarshal(body, &regResp); err != nil {
		return fmt.Errorf("decode enroll response: %w", err)
	}
	if regResp.NodeID == "" || regResp.NodeSecret == "" {
		return fmt.Errorf("server returned empty credentials")
	}

	return SaveConfig(configPath, Config{
		Server:     httpBase,
		NodeID:     regResp.NodeID,
		NodeSecret: regResp.NodeSecret,
		Name:       name,
		GroupName:  groupName,
	})
}

// Client manages the persistent reverse WSS link and local speedtest execution.
type Client struct {
	cfg        *Config
	httpBase   string
	wsURL      string
	cpuSampler *CPUSampler

	writeMu sync.Mutex
	conn    *websocket.Conn

	ipMu           sync.RWMutex
	directIP       string
	proxyIP        string
	ifacePublicIPs map[string]string
	directIPAt     time.Time

	testMu  sync.Mutex
	testing bool
}

// NewClient constructs a runtime agent client from loaded config.
func NewClient(cfg *Config) *Client {
	s := &CPUSampler{}
	_ = s.Sample()
	return &Client{
		cfg:        cfg,
		httpBase:   toHTTPBase(cfg.Server),
		wsURL:      toWSURL(cfg.Server),
		cpuSampler: s,
	}
}

// Run maintains a reconnecting WebSocket loop until ctx is cancelled.
func (c *Client) Run(ctx context.Context) {
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := c.connectAndServe(ctx)
		if ctx.Err() != nil {
			return
		}
		log.Printf("[agent] connection closed (%v), reconnecting in %s...", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (c *Client) connectAndServe(ctx context.Context) error {
	headers := http.Header{}
	headers.Set("X-Node-ID", c.cfg.NodeID)
	headers.Set("X-Node-Secret", c.cfg.NodeSecret)

	dialer := websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
	}
	conn, resp, err := dialer.DialContext(ctx, c.wsURL, headers)
	if err != nil {
		if resp != nil {
			return fmt.Errorf("dial status %d: %w", resp.StatusCode, err)
		}
		return err
	}

	c.writeMu.Lock()
	c.conn = conn
	c.writeMu.Unlock()

	defer func() {
		c.writeMu.Lock()
		c.conn = nil
		c.writeMu.Unlock()
		_ = conn.Close()
	}()

	log.Printf("[agent] connected to %s as node_id=%s", c.wsURL, c.cfg.NodeID)

	_ = c.sendHeartbeat()
	go c.refreshDirectIP(ctx, true)
	go c.flushOfflineQueue()

	hbInterval := time.Duration(c.cfg.HeartbeatSec) * time.Second
	if hbInterval < 10*time.Second {
		hbInterval = 30 * time.Second
	}

	hbDone := make(chan struct{})
	defer close(hbDone)
	go func() {
		ticker := time.NewTicker(hbInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-hbDone:
				return
			case <-ticker.C:
				if c.shouldRefreshDirectIP() {
					go c.refreshDirectIP(ctx, false)
				}
				if err := c.sendHeartbeat(); err != nil {
					log.Printf("[agent] heartbeat send failed: %v", err)
					return
				}
			}
		}
	}()

	conn.SetReadLimit(512 * 1024)
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		c.writeMu.Lock()
		defer c.writeMu.Unlock()
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(5*time.Second))
	})

	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))

		var env protocol.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}

		switch env.Type {
		case protocol.TypeSpeedtestStart:
			var cmd protocol.SpeedtestCommand
			if err := json.Unmarshal(env.Data, &cmd); err != nil {
				log.Printf("[agent] invalid speedtest command: %v", err)
				continue
			}
			go c.executeSpeedtest(ctx, env.TaskID, cmd)

		case protocol.TypeAgentUpdate:
			var cmd protocol.AgentUpdateCommand
			if err := json.Unmarshal(env.Data, &cmd); err != nil {
				log.Printf("[agent] invalid update command: %v", err)
				continue
			}
			go c.executeSelfUpdate(ctx, env.TaskID, cmd)

		case protocol.TypeAck:
			if env.TaskID != "" {
				c.removeQueuedResult(env.TaskID)
			}
		}
	}
}

func (c *Client) sendEnvelope(msgType, taskID string, payload any) error {
	frame, err := protocol.EncodeEnvelope(msgType, taskID, time.Now().Unix(), payload)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.conn == nil {
		return fmt.Errorf("not connected")
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteMessage(websocket.TextMessage, frame)
}

func (c *Client) getCachedEgress() (string, string, map[string]string) {
	c.ipMu.RLock()
	defer c.ipMu.RUnlock()
	copied := make(map[string]string, len(c.ifacePublicIPs))
	for k, v := range c.ifacePublicIPs {
		copied[k] = v
	}
	return c.directIP, c.proxyIP, copied
}

func (c *Client) shouldRefreshDirectIP() bool {
	c.ipMu.RLock()
	defer c.ipMu.RUnlock()
	return (c.directIP == "" && c.proxyIP == "") || time.Since(c.directIPAt) >= 15*time.Minute
}

func (c *Client) refreshDirectIP(ctx context.Context, forceHeartbeat bool) {
	ifaces := DiscoverInterfaces()
	res := ProbeAllEgress(ctx, ifaces)
	if res.DirectIP == "" && res.ProxyIP == "" && len(res.IfacePublicIPs) == 0 {
		return
	}
	c.ipMu.Lock()
	changed := res.DirectIP != c.directIP || res.ProxyIP != c.proxyIP || len(res.IfacePublicIPs) != len(c.ifacePublicIPs)
	if !changed {
		for k, v := range res.IfacePublicIPs {
			if c.ifacePublicIPs[k] != v {
				changed = true
				break
			}
		}
	}
	c.directIP = res.DirectIP
	c.proxyIP = res.ProxyIP
	c.ifacePublicIPs = res.IfacePublicIPs
	c.directIPAt = time.Now()
	c.ipMu.Unlock()

	if changed || forceHeartbeat {
		_ = c.sendHeartbeat()
	}
}

func (c *Client) sendHeartbeat() error {
	ifaces := DiscoverInterfaces()
	directIP, proxyIP, ifacePubs := c.getCachedEgress()
	for i := range ifaces {
		if pub := ifacePubs[ifaces[i].Name]; pub != "" {
			ifaces[i].PublicIP = pub
		}
	}
	wanIP := ""
	if len(ifaces) > 0 {
		wanIP = ifaces[0].IP
	}
	_, hasOokla := DetectOokla()
	return c.sendEnvelope(protocol.TypeHeartbeat, "", protocol.HeartbeatPayload{
		UptimeSec:    ReadUptimeSec(),
		CPUPct:       c.cpuSampler.Sample(),
		MemPct:       ReadMemPct(),
		OSType:       ReadOSType(),
		OSInfo:       ReadOSInfo(),
		Model:        ReadModel(),
		Arch:         ReadArch(),
		GoArch:       SelfGoArch(),
		AgentVersion: AgentVersion,
		AgentSHA256:  SelfSHA256(),
		HasOokla:     hasOokla,
		WanIP:        wanIP,
		DirectIP:     directIP,
		ProxyIP:      proxyIP,
		Interfaces:   ifaces,
	})
}

func (c *Client) executeSpeedtest(ctx context.Context, taskID string, cmd protocol.SpeedtestCommand) {
	c.testMu.Lock()
	if c.testing {
		c.testMu.Unlock()
		log.Printf("[agent] skip task %s: another speedtest is running", taskID)
		return
	}
	c.testing = true
	c.testMu.Unlock()

	defer func() {
		c.testMu.Lock()
		c.testing = false
		c.testMu.Unlock()
	}()

	log.Printf("[agent] starting speedtest task=%s engine=%s iface=%s", taskID, cmd.Engine, cmd.Interface)

	res := RunSpeedtest(ctx, taskID, cmd, c.httpBase, c.cfg.NodeID, c.cfg.NodeSecret, func(p protocol.SpeedtestProgress) {
		_ = c.sendEnvelope(protocol.TypeSpeedtestProgress, taskID, p)
	})

	log.Printf("[agent] finished speedtest task=%s status=%s down=%.2fMbps up=%.2fMbps ping=%.2fms",
		taskID, res.Status, res.DownloadMbps, res.UploadMbps, res.PingMs)

	c.saveQueuedResult(res)

	if err := c.sendEnvelope(protocol.TypeSpeedtestResult, taskID, res); err != nil {
		log.Printf("[agent] wss send failed (%v), trying HTTP fallback...", err)
		if c.reportViaHTTP(res) == nil {
			c.removeQueuedResult(taskID)
		}
	}
	go c.refreshDirectIP(ctx, false)
}

func (c *Client) executeSelfUpdate(ctx context.Context, taskID string, cmd protocol.AgentUpdateCommand) {
	c.testMu.Lock()
	if c.testing {
		c.testMu.Unlock()
		_ = c.sendEnvelope(protocol.TypeAgentUpdateProgress, taskID, protocol.AgentUpdateProgress{
			Phase:    "failed",
			ErrorMsg: "节点正在执行测速或更新任务，请稍后再试",
		})
		return
	}
	c.testing = true
	c.testMu.Unlock()

	defer func() {
		c.testMu.Lock()
		c.testing = false
		c.testMu.Unlock()
	}()

	err := PerformSelfUpdate(ctx, cmd, c.httpBase, func(p protocol.AgentUpdateProgress) {
		_ = c.sendEnvelope(protocol.TypeAgentUpdateProgress, taskID, p)
	}, func() {
		time.Sleep(250 * time.Millisecond)
		c.writeMu.Lock()
		if c.conn != nil {
			_ = c.conn.Close()
		}
		c.writeMu.Unlock()
	})
	if err != nil {
		log.Printf("[agent] OTA self-update failed: %v", err)
		_ = c.sendEnvelope(protocol.TypeAgentUpdateProgress, taskID, protocol.AgentUpdateProgress{
			Phase:    "failed",
			ErrorMsg: err.Error(),
		})
	}
}

func (c *Client) saveQueuedResult(res protocol.SpeedtestResult) {
	_ = os.MkdirAll(queueDir, 0o700)
	b, err := json.Marshal(res)
	if err != nil {
		return
	}
	path := filepath.Join(queueDir, sanitizeFilename(res.TaskID)+".json")
	_ = os.WriteFile(path, b, 0o600)
}

func (c *Client) removeQueuedResult(taskID string) {
	path := filepath.Join(queueDir, sanitizeFilename(taskID)+".json")
	_ = os.Remove(path)
}

func (c *Client) flushOfflineQueue() {
	entries, err := os.ReadDir(queueDir)
	if err != nil || len(entries) == 0 {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(queueDir, entry.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var res protocol.SpeedtestResult
		if err := json.Unmarshal(b, &res); err != nil {
			_ = os.Remove(path)
			continue
		}
		if err := c.reportViaHTTP(res); err == nil {
			_ = os.Remove(path)
			log.Printf("[agent] flushed queued speedtest result task=%s", res.TaskID)
		}
	}
}

func (c *Client) reportViaHTTP(res protocol.SpeedtestResult) error {
	b, err := json.Marshal(res)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, c.httpBase+"/api/v1/agent/report", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Node-ID", c.cfg.NodeID)
	req.Header.Set("X-Node-Secret", c.cfg.NodeSecret)

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("http report status %d", resp.StatusCode)
	}
	return nil
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "task"
	}
	return b.String()
}
