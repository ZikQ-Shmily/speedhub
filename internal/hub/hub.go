package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"openwrt-speedhub/internal/geoip"
	"openwrt-speedhub/internal/protocol"
	"openwrt-speedhub/internal/store"

	"github.com/gorilla/websocket"
)

// ActiveTask tracks an in-flight speedtest on a node (also serves as per-node lock).
type ActiveTask struct {
	TaskID      string  `json:"task_id"`
	BatchID     string  `json:"batch_id"`
	NodeID      string  `json:"node_id"`
	NodeName    string  `json:"node_name"`
	Engine      string  `json:"engine"`
	Interface   string  `json:"interface"`
	Phase       string  `json:"phase"`
	ProgressPct float64 `json:"progress_pct"`
	CurrentMbps float64 `json:"current_mbps"`
	PingMs      float64 `json:"ping_ms"`
	Message     string  `json:"message"`
	StartedAt   string  `json:"started_at"`

	doneCh chan struct{}
}

// DispatchOutcome reports the dispatch result for one node in a batch request.
type DispatchOutcome struct {
	NodeID  string `json:"node_id"`
	TaskID  string `json:"task_id,omitempty"`
	Status  string `json:"status"` // "started" | "queued" | "skipped"
	Message string `json:"message,omitempty"`
}

// AgentConn represents a connected OpenWrt/Linux agent WebSocket session.
type AgentConn struct {
	NodeID   string
	NodeName string
	PeerIP   string
	conn     *websocket.Conn
	send     chan []byte
	closeMu  sync.Mutex
	closed   bool
}

func (a *AgentConn) Send(data []byte) bool {
	a.closeMu.Lock()
	defer a.closeMu.Unlock()
	if a.closed {
		return false
	}
	select {
	case a.send <- data:
		return true
	default:
		return false
	}
}

func (a *AgentConn) Close() {
	a.closeMu.Lock()
	if !a.closed {
		a.closed = true
		close(a.send)
		_ = a.conn.Close()
	}
	a.closeMu.Unlock()
}

// AgentBinaryMeta describes one pre-built agent binary bundled in the server container.
type AgentBinaryMeta struct {
	Arch     string `json:"arch"`
	Filename string `json:"filename"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
}

// ActiveUpdate tracks an in-flight OTA agent update for a node.
type ActiveUpdate struct {
	TaskID       string  `json:"task_id"`
	NodeID       string  `json:"node_id"`
	NodeName     string  `json:"node_name"`
	Arch         string  `json:"arch"`
	TargetSHA256 string  `json:"target_sha256"`
	Phase        string  `json:"phase"`
	ProgressPct  float64 `json:"progress_pct"`
	Message      string  `json:"message"`
	StartedAt    string  `json:"started_at"`

	ackReceived bool
	doneCh      chan struct{}
}

// Hub coordinates live agent WebSocket sessions, task execution, OTA updates, egress GeoIP, and browser SSE clients.
type Hub struct {
	store *store.Store
	geo   *geoip.Resolver

	mu            sync.RWMutex
	serverVersion string
	agentManifest map[string]AgentBinaryMeta
	agents        map[string]*AgentConn
	directIPs     map[string]string
	proxyIPs      map[string]string
	running       map[string]*ActiveTask // keyed by node_id
	updating      map[string]*ActiveUpdate
	taskDone      map[string]chan struct{}
	sseClients    map[chan []byte]struct{}
}

// New creates a new Hub instance.
func New(st *store.Store) *Hub {
	return &Hub{
		store:         st,
		geo:           geoip.NewResolver(),
		agentManifest: make(map[string]AgentBinaryMeta),
		agents:        make(map[string]*AgentConn),
		directIPs:     make(map[string]string),
		proxyIPs:      make(map[string]string),
		running:       make(map[string]*ActiveTask),
		updating:      make(map[string]*ActiveUpdate),
		taskDone:      make(map[string]chan struct{}),
		sseClients:    make(map[chan []byte]struct{}),
	}
}

// SetAgentManifest registers bundled server-side agent binaries and their SHA-256 digests.
func (h *Hub) SetAgentManifest(version string, manifest map[string]AgentBinaryMeta) {
	h.mu.Lock()
	h.serverVersion = version
	h.agentManifest = manifest
	h.mu.Unlock()
}

// InferGoArch resolves a node's binary architecture key ("amd64" | "arm64" | "armv7").
func InferGoArch(goarch, arch string) string {
	g := strings.ToLower(strings.TrimSpace(goarch))
	if g == "amd64" || g == "arm64" || g == "armv7" {
		return g
	}
	a := strings.ToLower(strings.TrimSpace(arch))
	switch {
	case strings.Contains(a, "x86_64") || strings.Contains(a, "amd64"):
		return "amd64"
	case strings.Contains(a, "aarch64") || strings.Contains(a, "arm64"):
		return "arm64"
	case strings.Contains(a, "arm"):
		return "armv7"
	default:
		return ""
	}
}

// LatestAgentSHA returns the bundled SHA-256 for the node's architecture if available.
func (h *Hub) LatestAgentSHA(goarch, arch string) string {
	key := InferGoArch(goarch, arch)
	if key == "" {
		return ""
	}
	h.mu.RLock()
	meta, ok := h.agentManifest[key]
	h.mu.RUnlock()
	if !ok {
		return ""
	}
	return meta.SHA256
}

// EnrichNodeUpdateState sets UpdateAvailable and LatestSHA256 on a Node struct.
func (h *Hub) EnrichNodeUpdateState(n *store.Node) {
	latest := h.LatestAgentSHA(n.GoArch, n.Arch)
	n.LatestSHA256 = latest
	if latest == "" {
		n.UpdateAvailable = false
		return
	}
	n.UpdateAvailable = strings.ToLower(strings.TrimSpace(n.AgentSHA256)) != latest
}

// ActiveUpdates returns a snapshot of all currently running agent OTA updates.
func (h *Hub) ActiveUpdates() []ActiveUpdate {
	h.mu.RLock()
	defer h.mu.RUnlock()
	list := make([]ActiveUpdate, 0, len(h.updating))
	for _, u := range h.updating {
		list = append(list, *u)
	}
	return list
}

// RegisterAgent registers a new live WebSocket connection for a node and triggers automatic egress refresh.
func (h *Hub) RegisterAgent(nodeID, nodeName, peerIP string, conn *websocket.Conn) *AgentConn {
	ac := &AgentConn{
		NodeID:   nodeID,
		NodeName: nodeName,
		PeerIP:   strings.TrimSpace(peerIP),
		conn:     conn,
		send:     make(chan []byte, 64),
	}

	h.mu.Lock()
	if prev, ok := h.agents[nodeID]; ok {
		prev.Close()
	}
	h.agents[nodeID] = ac
	// Clear cached egress IPs so every reconnect freshly reconciles egress
	delete(h.directIPs, nodeID)
	delete(h.proxyIPs, nodeID)
	h.mu.Unlock()

	_ = h.store.SetNodeStatus(nodeID, "online")
	h.BroadcastUI("node.status", map[string]any{
		"node_id": nodeID,
		"status":  "online",
	})

	// Automatically trigger egress IP + GeoIP lookup whenever a node comes online/reconnects
	if geoip.IsPublicIP(ac.PeerIP) {
		go h.ReconcileEgress(nodeID, "", "", ac.PeerIP, "")
	}

	go h.writePump(ac)
	return ac
}

// ReconcileEgress resolves direct and optional proxy/secondary public IPs to region & ISP and persists them.
func (h *Hub) ReconcileEgress(nodeID, directIP, proxyIP, peerIP, fallbackISP string) {
	directIP = strings.TrimSpace(directIP)
	proxyIP = strings.TrimSpace(proxyIP)
	peerIP = strings.TrimSpace(peerIP)

	// Fill missing values from active connection & cached probes
	h.mu.RLock()
	if ac, ok := h.agents[nodeID]; ok && peerIP == "" {
		peerIP = ac.PeerIP
	}
	if directIP == "" {
		directIP = h.directIPs[nodeID]
	}
	if proxyIP == "" {
		proxyIP = h.proxyIPs[nodeID]
	}
	h.mu.RUnlock()

	// If directIP still empty, check whether DB already had a distinct valid direct public_ip
	if directIP == "" {
		if existing, err := h.store.GetNode(nodeID); err == nil && existing != nil {
			if geoip.IsPublicIP(existing.PublicIP) && existing.PublicIP != peerIP && existing.PublicIP != proxyIP {
				directIP = existing.PublicIP
			}
		}
	}

	hasDirect := geoip.IsPublicIP(directIP)
	hasProxy := geoip.IsPublicIP(proxyIP)
	hasPeer := geoip.IsPublicIP(peerIP)
	if !hasDirect && !hasProxy && !hasPeer {
		return
	}

	// Pick primary (direct/physical) vs secondary (tunnel/proxy/peer or multi-WAN)
	primaryIP := directIP
	if !hasDirect {
		if hasPeer {
			primaryIP = peerIP
		} else {
			primaryIP = proxyIP
		}
	}

	secondaryIP := ""
	if hasProxy && proxyIP != primaryIP {
		secondaryIP = proxyIP
	} else if hasPeer && peerIP != primaryIP {
		secondaryIP = peerIP
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var eg store.NodeEgress
	eg.UpdatedAt = time.Now().UTC().Format(time.RFC3339)

	resolveOne := func(ip, fbISP string) (string, string, string) {
		if info, ok := h.geo.Lookup(ctx, ip); ok {
			return info.Region, info.ISP, info.ISPCode
		}
		if fbISP != "" {
			name, code := geoip.ClassifyISP(fbISP, "")
			return "", name, code
		}
		return "", "", "os"
	}

	eg.PublicIP = primaryIP
	eg.PublicRegion, eg.PublicISP, eg.PublicISPCode = resolveOne(primaryIP, fallbackISP)

	if secondaryIP != "" {
		eg.ProxyIP = secondaryIP
		eg.ProxyRegion, eg.ProxyISP, eg.ProxyISPCode = resolveOne(secondaryIP, "")
	}

	if err := h.store.UpdateNodeEgress(nodeID, eg); err != nil {
		log.Printf("[hub] update egress failed node=%s: %v", nodeID, err)
		return
	}

	h.BroadcastUI("node.egress", map[string]any{
		"node_id":           nodeID,
		"public_ip":         eg.PublicIP,
		"public_region":     eg.PublicRegion,
		"public_isp":        eg.PublicISP,
		"public_isp_code":   eg.PublicISPCode,
		"proxy_ip":          eg.ProxyIP,
		"proxy_region":      eg.ProxyRegion,
		"proxy_isp":         eg.ProxyISP,
		"proxy_isp_code":    eg.ProxyISPCode,
		"egress_updated_at": eg.UpdatedAt,
	})
}

// UnregisterAgent cleans up when an agent disconnects.
func (h *Hub) UnregisterAgent(ac *AgentConn) {
	h.mu.Lock()
	current, ok := h.agents[ac.NodeID]
	isSame := ok && current == ac
	var interrupted *ActiveTask
	if isSame {
		delete(h.agents, ac.NodeID)
		if t, busy := h.running[ac.NodeID]; busy {
			interrupted = t
			delete(h.running, ac.NodeID)
			delete(h.taskDone, t.TaskID)
		}
	}
	h.mu.Unlock()

	ac.Close()

	if isSame {
		_ = h.store.SetNodeStatus(ac.NodeID, "offline")
		h.BroadcastUI("node.status", map[string]any{
			"node_id": ac.NodeID,
			"status":  "offline",
		})
		if interrupted != nil {
			close(interrupted.doneCh)
			_ = h.store.UpdateTaskStatus(interrupted.TaskID, protocol.TaskFailed)
			h.BroadcastUI("speedtest.failed", map[string]any{
				"task_id": interrupted.TaskID,
				"node_id": ac.NodeID,
				"error":   "节点在测速过程中断开了连接（如测速完成将在恢复联网后通过队列补传）",
			})
		}
	}
}

func (h *Hub) writePump(ac *AgentConn) {
	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case msg, ok := <-ac.send:
			_ = ac.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if !ok {
				_ = ac.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := ac.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				log.Printf("[hub] write error to node %s: %v", ac.NodeID, err)
				ac.Close()
				return
			}
		case <-ticker.C:
			_ = ac.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := ac.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				ac.Close()
				return
			}
		}
	}
}

// ServeAgentReadLoop reads incoming frames from an OpenWrt agent until disconnect.
func (h *Hub) ServeAgentReadLoop(ac *AgentConn) {
	defer h.UnregisterAgent(ac)

	ac.conn.SetReadLimit(1 << 20) // 1MB max frame (covers raw Ookla JSON)
	_ = ac.conn.SetReadDeadline(time.Now().Add(75 * time.Second))
	ac.conn.SetPongHandler(func(string) error {
		return ac.conn.SetReadDeadline(time.Now().Add(75 * time.Second))
	})

	for {
		_, raw, err := ac.conn.ReadMessage()
		if err != nil {
			return
		}
		_ = ac.conn.SetReadDeadline(time.Now().Add(75 * time.Second))

		var env protocol.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			log.Printf("[hub] invalid json from node %s: %v", ac.NodeID, err)
			continue
		}

		switch env.Type {
		case protocol.TypeHeartbeat:
			var hb protocol.HeartbeatPayload
			if err := json.Unmarshal(env.Data, &hb); err == nil {
				_ = h.store.UpdateNodeHeartbeat(ac.NodeID, hb)
				h.checkUpdateCompleted(ac.NodeID, hb.AgentVersion, hb.AgentSHA256)
				hbDirect := strings.TrimSpace(hb.DirectIP)
				hbProxy := strings.TrimSpace(hb.ProxyIP)
				for _, ifc := range hb.Interfaces {
					if !geoip.IsPublicIP(ifc.PublicIP) {
						continue
					}
					if hbDirect == "" {
						hbDirect = ifc.PublicIP
					} else if hbProxy == "" && ifc.PublicIP != hbDirect {
						hbProxy = ifc.PublicIP
					}
				}
				if geoip.IsPublicIP(hbDirect) || geoip.IsPublicIP(hbProxy) {
					h.mu.Lock()
					prevDirect := h.directIPs[ac.NodeID]
					prevProxy := h.proxyIPs[ac.NodeID]
					changed := false
					if geoip.IsPublicIP(hbDirect) && prevDirect != hbDirect {
						h.directIPs[ac.NodeID] = hbDirect
						changed = true
					}
					if geoip.IsPublicIP(hbProxy) && prevProxy != hbProxy {
						h.proxyIPs[ac.NodeID] = hbProxy
						changed = true
					}
					h.mu.Unlock()
					if changed {
						go h.ReconcileEgress(ac.NodeID, hbDirect, hbProxy, ac.PeerIP, "")
					}
				}
				latestSHA := h.LatestAgentSHA(hb.GoArch, hb.Arch)
				updateAvail := latestSHA != "" && strings.ToLower(strings.TrimSpace(hb.AgentSHA256)) != latestSHA
				h.BroadcastUI("node.heartbeat", map[string]any{
					"node_id":          ac.NodeID,
					"os_type":          hb.OSType,
					"os_info":          hb.OSInfo,
					"agent_version":    hb.AgentVersion,
					"agent_sha256":     hb.AgentSHA256,
					"latest_sha256":    latestSHA,
					"update_available": updateAvail,
					"cpu_pct":          hb.CPUPct,
					"mem_pct":          hb.MemPct,
					"uptime_sec":       hb.UptimeSec,
					"wan_ip":           hb.WanIP,
					"has_ookla":        hb.HasOokla,
					"interfaces":       hb.Interfaces,
				})
			}

		case protocol.TypeAgentUpdateProgress:
			var p protocol.AgentUpdateProgress
			if err := json.Unmarshal(env.Data, &p); err == nil {
				h.handleUpdateProgress(ac.NodeID, env.TaskID, p)
			}

		case protocol.TypeSpeedtestProgress:
			var p protocol.SpeedtestProgress
			if err := json.Unmarshal(env.Data, &p); err == nil {
				h.handleProgress(ac.NodeID, env.TaskID, p)
			}

		case protocol.TypeSpeedtestResult:
			var res protocol.SpeedtestResult
			if err := json.Unmarshal(env.Data, &res); err == nil {
				if res.TaskID == "" {
					res.TaskID = env.TaskID
				}
				h.HandleResult(ac.NodeID, res)
				// Send ACK so agent can delete local queue copy
				ackFrame, _ := protocol.EncodeEnvelope(protocol.TypeAck, res.TaskID, time.Now().Unix(), map[string]string{
					"status": "ok",
				})
				ac.Send(ackFrame)
			}
		}
	}
}

func (h *Hub) handleProgress(nodeID, taskID string, p protocol.SpeedtestProgress) {
	h.mu.Lock()
	t, ok := h.running[nodeID]
	var snapshot ActiveTask
	if ok && (taskID == "" || t.TaskID == taskID) {
		t.Phase = p.Phase
		t.ProgressPct = p.ProgressPct
		t.CurrentMbps = p.CurrentMbps
		if p.PingMs > 0 {
			t.PingMs = p.PingMs
		}
		if p.Message != "" {
			t.Message = p.Message
		}
		snapshot = *t
	}
	h.mu.Unlock()

	if ok {
		h.BroadcastUI("speedtest.progress", snapshot)
	}
}

// HandleResult saves a finished speedtest result (from WSS or HTTP fallback) and notifies the UI.
func (h *Hub) HandleResult(nodeID string, res protocol.SpeedtestResult) (*store.ResultRecord, error) {
	rec, created, err := h.store.SaveResult(nodeID, res)
	if err != nil {
		log.Printf("[hub] save result error node=%s task=%s: %v", nodeID, res.TaskID, err)
		return nil, err
	}

	h.mu.Lock()
	if t, ok := h.running[nodeID]; ok && (res.TaskID == "" || t.TaskID == res.TaskID) {
		delete(h.running, nodeID)
		delete(h.taskDone, t.TaskID)
		close(t.doneCh)
	} else if ch, ok := h.taskDone[res.TaskID]; ok {
		delete(h.taskDone, res.TaskID)
		close(ch)
	}
	h.mu.Unlock()

	if created && rec != nil {
		// If speedtest returned a public external IP (e.g. Ookla), also refresh egress GeoIP automatically
		if geoip.IsPublicIP(res.ExternalIP) {
			h.mu.Lock()
			cachedDirect := h.directIPs[nodeID]
			if cachedDirect == "" {
				h.directIPs[nodeID] = res.ExternalIP
				cachedDirect = res.ExternalIP
			}
			h.mu.Unlock()
			if cachedDirect != res.ExternalIP {
				go h.ReconcileEgress(nodeID, cachedDirect, res.ExternalIP, "", "")
			} else {
				go h.ReconcileEgress(nodeID, res.ExternalIP, "", "", res.ISP)
			}
		}
		// Omit bulky raw_json on SSE broadcast
		slim := *rec
		slim.RawJSON = ""
		h.BroadcastUI("speedtest.result", slim)
	}
	return rec, nil
}

// DisconnectNode force-closes an agent connection (e.g., after node deletion).
func (h *Hub) DisconnectNode(nodeID string) {
	h.mu.Lock()
	ac, ok := h.agents[nodeID]
	if ok {
		delete(h.agents, nodeID)
	}
	h.mu.Unlock()
	if ok {
		ac.Close()
	}
}

// ActiveTasks returns a snapshot of all currently running speedtest tasks.
func (h *Hub) ActiveTasks() []ActiveTask {
	h.mu.RLock()
	defer h.mu.RUnlock()
	list := make([]ActiveTask, 0, len(h.running))
	for _, t := range h.running {
		list = append(list, *t)
	}
	return list
}

// ConnectedCount returns the number of live WebSocket agent connections.
func (h *Hub) ConnectedCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.agents)
}

// IsConnected reports whether the given node currently has an active WebSocket session.
func (h *Hub) IsConnected(nodeID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.agents[nodeID]
	return ok
}

// DispatchBatch dispatches speedtest commands to one or more OpenWrt nodes.
// strategy: "parallel" (default) or "staggered" (sequential one-by-one).
func (h *Hub) DispatchBatch(nodeIDs []string, cmd protocol.SpeedtestCommand, strategy string) (string, []DispatchOutcome, error) {
	if err := cmd.Validate(); err != nil {
		return "", nil, err
	}
	if len(nodeIDs) == 0 {
		return "", nil, fmt.Errorf("at least one node_id is required")
	}

	batchID := "bat_" + store.RandomHex(5)
	outcomes := make([]DispatchOutcome, 0, len(nodeIDs))

	// Deduplicate nodeIDs while preserving order
	seen := make(map[string]bool)
	uniqueIDs := make([]string, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		if !seen[id] {
			seen[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}

	if strategy == "staggered" && len(uniqueIDs) > 1 {
		validQueue := make([]string, 0, len(uniqueIDs))
		for _, id := range uniqueIDs {
			h.mu.RLock()
			_, online := h.agents[id]
			_, busy := h.running[id]
			h.mu.RUnlock()
			if !online {
				outcomes = append(outcomes, DispatchOutcome{NodeID: id, Status: "skipped", Message: "节点离线"})
				continue
			}
			if busy {
				outcomes = append(outcomes, DispatchOutcome{NodeID: id, Status: "skipped", Message: "节点正在测速中"})
				continue
			}
			validQueue = append(validQueue, id)
			outcomes = append(outcomes, DispatchOutcome{NodeID: id, Status: "queued", Message: "已加入错峰串行队列"})
		}

		if len(validQueue) > 0 {
			go h.runStaggeredBatch(batchID, validQueue, cmd)
		}
		return batchID, outcomes, nil
	}

	// Parallel dispatch
	for _, id := range uniqueIDs {
		taskID, err := h.dispatchOne(batchID, id, cmd)
		if err != nil {
			outcomes = append(outcomes, DispatchOutcome{NodeID: id, Status: "skipped", Message: err.Error()})
			continue
		}
		outcomes = append(outcomes, DispatchOutcome{NodeID: id, TaskID: taskID, Status: "started"})
	}
	return batchID, outcomes, nil
}

func (h *Hub) runStaggeredBatch(batchID string, nodeIDs []string, cmd protocol.SpeedtestCommand) {
	for idx, id := range nodeIDs {
		taskID, err := h.dispatchOne(batchID, id, cmd)
		if err != nil {
			log.Printf("[hub] staggered batch %s skip node %s: %v", batchID, id, err)
			continue
		}
		h.mu.RLock()
		doneCh := h.taskDone[taskID]
		h.mu.RUnlock()
		if doneCh != nil {
			waitDur := time.Duration(cmd.TimeoutSec+15) * time.Second
			select {
			case <-doneCh:
			case <-time.After(waitDur):
			}
		}
		if idx < len(nodeIDs)-1 {
			time.Sleep(2 * time.Second)
		}
	}
}

func (h *Hub) dispatchOne(batchID, nodeID string, cmd protocol.SpeedtestCommand) (string, error) {
	h.mu.Lock()
	ac, online := h.agents[nodeID]
	if !online {
		h.mu.Unlock()
		return "", fmt.Errorf("节点离线")
	}
	if _, busy := h.running[nodeID]; busy {
		h.mu.Unlock()
		return "", fmt.Errorf("节点正在测速中")
	}

	taskID := "tsk_" + time.Now().Format("20060102_150405") + "_" + store.RandomHex(3)
	now := time.Now().UTC().Format(time.RFC3339)

	nodeName := ac.NodeName
	if n, err := h.store.GetNode(nodeID); err == nil && n != nil {
		nodeName = n.Name
		ac.NodeName = n.Name
	}

	doneCh := make(chan struct{})
	active := &ActiveTask{
		TaskID:      taskID,
		BatchID:     batchID,
		NodeID:      nodeID,
		NodeName:    nodeName,
		Engine:      cmd.Engine,
		Interface:   cmd.Interface,
		Phase:       "init",
		ProgressPct: 2,
		Message:     "指令已下发，等待节点启动测速...",
		StartedAt:   now,
		doneCh:      doneCh,
	}
	h.running[nodeID] = active
	h.taskDone[taskID] = doneCh
	h.mu.Unlock()

	if err := h.store.CreateTask(store.TaskRecord{
		ID:            taskID,
		BatchID:       batchID,
		NodeID:        nodeID,
		Engine:        cmd.Engine,
		InterfaceName: cmd.Interface,
		ServerID:      cmd.ServerID,
		Status:        protocol.TaskRunning,
		CreatedAt:     now,
		StartedAt:     now,
	}); err != nil {
		h.cleanupActiveTask(nodeID, taskID)
		return "", fmt.Errorf("create task failed: %w", err)
	}

	frame, err := protocol.EncodeEnvelope(protocol.TypeSpeedtestStart, taskID, time.Now().Unix(), cmd)
	if err != nil {
		h.cleanupActiveTask(nodeID, taskID)
		return "", err
	}
	if !ac.Send(frame) {
		h.cleanupActiveTask(nodeID, taskID)
		_ = h.store.UpdateTaskStatus(taskID, protocol.TaskFailed)
		return "", fmt.Errorf("发送指令失败，节点通道阻塞")
	}

	h.BroadcastUI("speedtest.started", *active)

	// Watchdog: release per-node lock if agent never replies within timeout+30s
	go h.watchTaskTimeout(nodeID, taskID, doneCh, time.Duration(cmd.TimeoutSec+30)*time.Second)

	return taskID, nil
}

func (h *Hub) watchTaskTimeout(nodeID, taskID string, doneCh chan struct{}, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-doneCh:
		return
	case <-timer.C:
		h.mu.Lock()
		t, ok := h.running[nodeID]
		timedOut := ok && t.TaskID == taskID
		if timedOut {
			delete(h.running, nodeID)
			delete(h.taskDone, taskID)
			close(t.doneCh)
		}
		h.mu.Unlock()
		if timedOut {
			_, _, _ = h.store.SaveResult(nodeID, protocol.SpeedtestResult{
				TaskID:   taskID,
				Status:   protocol.TaskTimeout,
				Engine:   t.Engine,
				ErrorMsg: "等待节点回传超时",
				TestedAt: time.Now().UTC().Format(time.RFC3339),
			})
			h.BroadcastUI("speedtest.failed", map[string]any{
				"task_id": taskID,
				"node_id": nodeID,
				"error":   "等待节点回传超时",
			})
		}
	}
}

func (h *Hub) cleanupActiveTask(nodeID, taskID string) {
	h.mu.Lock()
	if t, ok := h.running[nodeID]; ok && t.TaskID == taskID {
		delete(h.running, nodeID)
		delete(h.taskDone, taskID)
		close(t.doneCh)
	}
	h.mu.Unlock()
}

// DispatchAgentUpdate dispatches OTA self-update commands to selected or all outdated online nodes.
func (h *Hub) DispatchAgentUpdate(nodeIDs []string, allOutdated bool) ([]DispatchOutcome, error) {
	if allOutdated {
		nodes, err := h.store.ListNodes()
		if err != nil {
			return nil, err
		}
		nodeIDs = make([]string, 0)
		for i := range nodes {
			if !h.IsConnected(nodes[i].ID) {
				continue
			}
			h.EnrichNodeUpdateState(&nodes[i])
			if nodes[i].UpdateAvailable {
				nodeIDs = append(nodeIDs, nodes[i].ID)
			}
		}
	}
	if len(nodeIDs) == 0 {
		return []DispatchOutcome{}, nil
	}

	seen := make(map[string]bool)
	outcomes := make([]DispatchOutcome, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		taskID, err := h.dispatchUpdateOne(id)
		if err != nil {
			outcomes = append(outcomes, DispatchOutcome{NodeID: id, Status: "skipped", Message: err.Error()})
			continue
		}
		outcomes = append(outcomes, DispatchOutcome{NodeID: id, TaskID: taskID, Status: "started"})
	}
	return outcomes, nil
}

func (h *Hub) dispatchUpdateOne(nodeID string) (string, error) {
	node, err := h.store.GetNode(nodeID)
	if err != nil {
		return "", fmt.Errorf("节点不存在")
	}
	archKey := InferGoArch(node.GoArch, node.Arch)
	if archKey == "" {
		return "", fmt.Errorf("无法识别节点架构 (%s)", node.Arch)
	}

	h.mu.Lock()
	ac, online := h.agents[nodeID]
	if !online {
		h.mu.Unlock()
		return "", fmt.Errorf("节点离线")
	}
	if _, busy := h.running[nodeID]; busy {
		h.mu.Unlock()
		return "", fmt.Errorf("节点正在测速中，请稍后更新")
	}
	if _, busy := h.updating[nodeID]; busy {
		h.mu.Unlock()
		return "", fmt.Errorf("节点正在更新中")
	}
	meta, hasBin := h.agentManifest[archKey]
	if !hasBin || meta.SHA256 == "" {
		h.mu.Unlock()
		return "", fmt.Errorf("管理端未内置 %s 架构的 Agent 程序", archKey)
	}

	taskID := "upd_" + time.Now().Format("20060102_150405") + "_" + store.RandomHex(3)
	doneCh := make(chan struct{})
	upd := &ActiveUpdate{
		TaskID:       taskID,
		NodeID:       nodeID,
		NodeName:     node.Name,
		Arch:         archKey,
		TargetSHA256: meta.SHA256,
		Phase:        "init",
		ProgressPct:  5,
		Message:      "已下发远程更新指令，等待节点响应...",
		StartedAt:    time.Now().UTC().Format(time.RFC3339),
		doneCh:       doneCh,
	}
	h.updating[nodeID] = upd
	targetVer := h.serverVersion
	h.mu.Unlock()

	cmd := protocol.AgentUpdateCommand{
		TargetVersion:  targetVer,
		ExpectedSHA256: meta.SHA256,
	}
	frame, err := protocol.EncodeEnvelope(protocol.TypeAgentUpdate, taskID, time.Now().Unix(), cmd)
	if err != nil {
		h.clearActiveUpdate(nodeID, taskID)
		return "", err
	}
	if !ac.Send(frame) {
		h.clearActiveUpdate(nodeID, taskID)
		return "", fmt.Errorf("节点通道阻塞，发送更新指令失败")
	}

	h.BroadcastUI("agent.update_progress", *upd)
	go h.watchUpdateLifecycle(nodeID, taskID, doneCh)
	return taskID, nil
}

func (h *Hub) handleUpdateProgress(nodeID, taskID string, p protocol.AgentUpdateProgress) {
	h.mu.Lock()
	u, ok := h.updating[nodeID]
	if !ok || (taskID != "" && u.TaskID != taskID) {
		h.mu.Unlock()
		return
	}
	u.ackReceived = true
	if p.Phase == "failed" {
		delete(h.updating, nodeID)
		close(u.doneCh)
		nodeName := u.NodeName
		h.mu.Unlock()
		h.BroadcastUI("agent.update_failed", map[string]any{
			"task_id":   u.TaskID,
			"node_id":   nodeID,
			"node_name": nodeName,
			"error":     p.ErrorMsg,
		})
		return
	}
	u.Phase = p.Phase
	u.ProgressPct = p.ProgressPct
	if p.Message != "" {
		u.Message = p.Message
	}
	snap := *u
	h.mu.Unlock()

	h.BroadcastUI("agent.update_progress", snap)
}

func (h *Hub) checkUpdateCompleted(nodeID, newVersion, newSHA string) {
	newSHA = strings.ToLower(strings.TrimSpace(newSHA))
	if newSHA == "" {
		return
	}
	h.mu.Lock()
	u, ok := h.updating[nodeID]
	if !ok || u.TargetSHA256 != newSHA {
		h.mu.Unlock()
		return
	}
	delete(h.updating, nodeID)
	close(u.doneCh)
	nodeName := u.NodeName
	taskID := u.TaskID
	h.mu.Unlock()

	h.BroadcastUI("agent.update_done", map[string]any{
		"task_id":       taskID,
		"node_id":       nodeID,
		"node_name":     nodeName,
		"agent_version": newVersion,
		"agent_sha256":  newSHA,
	})
}

func (h *Hub) clearActiveUpdate(nodeID, taskID string) {
	h.mu.Lock()
	if u, ok := h.updating[nodeID]; ok && u.TaskID == taskID {
		delete(h.updating, nodeID)
		close(u.doneCh)
	}
	h.mu.Unlock()
}

func (h *Hub) watchUpdateLifecycle(nodeID, taskID string, doneCh chan struct{}) {
	// 1. Wait up to 15s for initial agent progress response (detects pre-OTA older binaries)
	ackTimer := time.NewTimer(15 * time.Second)
	defer ackTimer.Stop()
	select {
	case <-doneCh:
		return
	case <-ackTimer.C:
		h.mu.Lock()
		u, ok := h.updating[nodeID]
		noAck := ok && u.TaskID == taskID && !u.ackReceived
		var nodeName string
		if noAck {
			nodeName = u.NodeName
			delete(h.updating, nodeID)
			close(u.doneCh)
		}
		h.mu.Unlock()
		if noAck {
			h.BroadcastUI("agent.update_failed", map[string]any{
				"task_id":   taskID,
				"node_id":   nodeID,
				"node_name": nodeName,
				"error":     "该节点当前为旧版 Agent，暂不支持远程自更新；请在终端先手动升级一次二进制",
			})
			return
		}
	}

	// 2. Overall 120s timeout waiting for hot-restart reconnect with new SHA
	totalTimer := time.NewTimer(120 * time.Second)
	defer totalTimer.Stop()
	select {
	case <-doneCh:
		return
	case <-totalTimer.C:
		h.mu.Lock()
		u, ok := h.updating[nodeID]
		timedOut := ok && u.TaskID == taskID
		var nodeName string
		if timedOut {
			nodeName = u.NodeName
			delete(h.updating, nodeID)
			close(u.doneCh)
		}
		h.mu.Unlock()
		if timedOut {
			h.BroadcastUI("agent.update_failed", map[string]any{
				"task_id":   taskID,
				"node_id":   nodeID,
				"node_name": nodeName,
				"error":     "等待节点更新后重连超时，请检查节点日志",
			})
		}
	}
}

// SubscribeSSE registers a browser SSE listener channel.
func (h *Hub) SubscribeSSE() chan []byte {
	ch := make(chan []byte, 32)
	h.mu.Lock()
	h.sseClients[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

// UnsubscribeSSE removes a browser SSE listener channel.
func (h *Hub) UnsubscribeSSE(ch chan []byte) {
	h.mu.Lock()
	if _, ok := h.sseClients[ch]; ok {
		delete(h.sseClients, ch)
		close(ch)
	}
	h.mu.Unlock()
}

// BroadcastUI fans out an event to all connected admin Web UI tabs.
func (h *Hub) BroadcastUI(event string, data any) {
	payload, err := json.Marshal(protocol.UIEvent{Event: event, Data: data})
	if err != nil {
		return
	}
	h.mu.RLock()
	for ch := range h.sseClients {
		select {
		case ch <- payload:
		default:
			// Drop slow client message to avoid blocking hub
		}
	}
	h.mu.RUnlock()
}
