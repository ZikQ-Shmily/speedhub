package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"openwrt-speedhub/internal/hub"
	"openwrt-speedhub/internal/protocol"
	"openwrt-speedhub/internal/store"

	"github.com/gorilla/websocket"
)

// ServerVersion is injected at build time via -ldflags.
var ServerVersion = "dev"

// Config holds server runtime configuration.
type Config struct {
	ListenAddr        string
	DBPath            string
	DataDir           string
	AgentsDir         string
	AdminUser         string
	AdminPass         string
	PublicURL         string
	SessionSecret     string
	DataRetentionDays int
}

// Server wraps HTTP handlers, auth, hub, and SQLite storage.
type Server struct {
	cfg       Config
	store     *store.Store
	hub       *hub.Hub
	auth      *AuthManager
	upgrader  websocket.Upgrader
	ooklaMu   sync.Mutex
	randChunk []byte
}

// New constructs a configured Server.
func New(cfg Config, st *store.Store, h *hub.Hub) (*Server, error) {
	auth, err := NewAuthManager(cfg.AdminUser, cfg.AdminPass, cfg.SessionSecret, cfg.DataDir)
	if err != nil {
		return nil, err
	}

	// Pre-generate a 256KB incompressible random chunk for VPS direct download tests.
	chunk := make([]byte, 256*1024)
	_, _ = rand.Read(chunk)

	manifest := loadAgentManifest(cfg.AgentsDir)
	h.SetAgentManifest(ServerVersion, manifest)
	if len(manifest) > 0 {
		log.Printf("[server] loaded %d bundled agent binaries (version=%s)", len(manifest), ServerVersion)
	}

	return &Server{
		cfg:   cfg,
		store: st,
		hub:   h,
		auth:  auth,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  8192,
			WriteBufferSize: 8192,
			CheckOrigin: func(r *http.Request) bool {
				return true
			},
		},
		randChunk: chunk,
	}, nil
}

func loadAgentManifest(agentsDir string) map[string]hub.AgentBinaryMeta {
	manifest := make(map[string]hub.AgentBinaryMeta)
	for _, arch := range []string{"amd64", "arm64", "armv7"} {
		filename := "speedhub-agent-linux-" + arch
		fullPath := filepath.Join(agentsDir, filename)
		f, err := os.Open(fullPath)
		if err != nil {
			continue
		}
		h := sha256.New()
		n, copyErr := io.Copy(h, f)
		_ = f.Close()
		if copyErr != nil || n == 0 {
			continue
		}
		manifest[arch] = hub.AgentBinaryMeta{
			Arch:     arch,
			Filename: filename,
			SHA256:   hex.EncodeToString(h.Sum(nil)),
			Size:     n,
		}
	}
	return manifest
}

// Routes builds the application HTTP router.
func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	// Health
	mux.HandleFunc("GET /healthz", s.handleHealth)

	// Auth
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/v1/auth/me", s.handleMe)

	// OpenWrt Agent endpoints
	mux.HandleFunc("POST /api/v1/agent/register", s.handleAgentRegister)
	mux.HandleFunc("GET /ws/agent", s.handleAgentWS)
	mux.HandleFunc("POST /api/v1/agent/report", s.handleAgentReport)

	// VPS built-in direct speedtest endpoints (authenticated by node credentials)
	mux.HandleFunc("GET /speedtest/ping", s.handleSpeedtestPing)
	mux.HandleFunc("GET /speedtest/download", s.handleSpeedtestDownload)
	mux.HandleFunc("POST /speedtest/upload", s.handleSpeedtestUpload)

	// OpenWrt installer & binary distribution
	mux.HandleFunc("GET /install.sh", s.handleInstallScript)
	mux.HandleFunc("GET /downloads/{filename}", s.handleDownloadAgent)
	mux.HandleFunc("GET /downloads/ookla/{arch}", s.handleDownloadOokla)

	// Admin APIs
	mux.HandleFunc("GET /api/v1/overview", s.auth.RequireAuth(s.handleOverview))
	mux.HandleFunc("GET /api/v1/nodes", s.auth.RequireAuth(s.handleListNodes))
	mux.HandleFunc("PATCH /api/v1/nodes/{id}", s.auth.RequireAuth(s.handleUpdateNode))
	mux.HandleFunc("DELETE /api/v1/nodes/{id}", s.auth.RequireAuth(s.handleDeleteNode))
	mux.HandleFunc("POST /api/v1/speedtests", s.auth.RequireAuth(s.handleDispatchSpeedtest))
	mux.HandleFunc("GET /api/v1/speedtests/active", s.auth.RequireAuth(s.handleActiveSpeedtests))
	mux.HandleFunc("POST /api/v1/agents/update", s.auth.RequireAuth(s.handleDispatchAgentUpdate))
	mux.HandleFunc("GET /api/v1/results", s.auth.RequireAuth(s.handleListResults))
	mux.HandleFunc("GET /api/v1/results/{id}", s.auth.RequireAuth(s.handleGetResult))
	mux.HandleFunc("GET /api/v1/enrollment-token", s.auth.RequireAuth(s.handleGetEnrollmentToken))
	mux.HandleFunc("POST /api/v1/enrollment-token/rotate", s.auth.RequireAuth(s.handleRotateEnrollmentToken))
	mux.HandleFunc("GET /api/v1/events", s.auth.RequireAuth(s.handleSSE))

	// Embedded Web UI
	mux.Handle("/", webFileServer())

	return withSecurityHeaders(mux)
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	return dec.Decode(dst)
}

func (s *Server) detectPublicURL(r *http.Request) string {
	if strings.TrimSpace(s.cfg.PublicURL) != "" {
		return strings.TrimRight(strings.TrimSpace(s.cfg.PublicURL), "/")
	}
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"connected_nodes": s.hub.ConnectedCount(),
		"time":            time.Now().UTC().Format(time.RFC3339),
	})
}

// --- Auth Handlers ---

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的请求格式"})
		return
	}
	if err := s.auth.VerifyCredentials(r, body.Username, body.Password); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	if err := s.auth.SetSession(w, r, body.Username); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "创建会话失败"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "username": body.Username})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearSession(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user := s.auth.CurrentUser(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": user != "",
		"username":      user,
	})
}

// --- OpenWrt Agent Handlers ---

func (s *Server) authenticateAgentRequest(r *http.Request) (*store.Node, error) {
	nodeID := strings.TrimSpace(r.Header.Get("X-Node-ID"))
	secret := strings.TrimSpace(r.Header.Get("X-Node-Secret"))
	if nodeID == "" || secret == "" {
		return nil, fmt.Errorf("missing agent credentials")
	}
	return s.store.AuthenticateNode(nodeID, secret)
}

func (s *Server) handleAgentRegister(w http.ResponseWriter, r *http.Request) {
	var req protocol.RegisterRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json payload"})
		return
	}
	tok, err := s.store.ValidateEnrollmentToken(req.EnrollmentToken)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "无效或已失效的接入令牌"})
		return
	}
	nodeID, secret, err := s.store.RegisterNode(req, tok.DefaultGroup)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "节点注册失败"})
		return
	}
	peerIP := clientIP(r)
	log.Printf("[server] enrolled new node id=%s name=%q os=%s arch=%s peer=%s", nodeID, req.Name, req.OSInfo, req.Arch, peerIP)
	go s.hub.ReconcileEgress(nodeID, req.DirectIP, req.ProxyIP, peerIP, "")
	s.hub.BroadcastUI("node.registered", map[string]string{"node_id": nodeID, "name": req.Name})

	writeJSON(w, http.StatusCreated, protocol.RegisterResponse{
		NodeID:     nodeID,
		NodeSecret: secret,
	})
}

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	node, err := s.authenticateAgentRequest(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized agent"})
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[server] ws upgrade failed node=%s: %v", node.ID, err)
		return
	}
	peerIP := clientIP(r)
	log.Printf("[server] agent connected node=%s name=%q remote=%s", node.ID, node.Name, peerIP)
	ac := s.hub.RegisterAgent(node.ID, node.Name, peerIP, conn)
	s.hub.ServeAgentReadLoop(ac)
	log.Printf("[server] agent disconnected node=%s name=%q", node.ID, node.Name)
}

func (s *Server) handleAgentReport(w http.ResponseWriter, r *http.Request) {
	node, err := s.authenticateAgentRequest(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized agent"})
		return
	}
	var res protocol.SpeedtestResult
	if err := decodeJSON(r, &res); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid result payload"})
		return
	}
	if res.TaskID == "" {
		res.TaskID = "tsk_manual_" + store.RandomHex(5)
	}
	rec, err := s.hub.HandleResult(node.ID, res)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result_id": rec.ID})
}

// --- VPS Built-in Direct Speedtest Target (Agent-authenticated) ---

func (s *Server) handleSpeedtestPing(w http.ResponseWriter, r *http.Request) {
	if _, err := s.authenticateAgentRequest(r); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("pong"))
}

func (s *Server) handleSpeedtestDownload(w http.ResponseWriter, r *http.Request) {
	if _, err := s.authenticateAgentRequest(r); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	sizeBytes := int64(25 * 1024 * 1024) // Default 25MB
	if q := r.URL.Query().Get("bytes"); q != "" {
		if parsed, err := strconv.ParseInt(q, 10, 64); err == nil && parsed > 0 {
			sizeBytes = parsed
		}
	}
	const maxBytes = int64(100 * 1024 * 1024) // Cap at 100MB per request
	if sizeBytes > maxBytes {
		sizeBytes = maxBytes
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(sizeBytes, 10))
	w.Header().Set("Cache-Control", "no-store")

	remaining := sizeBytes
	for remaining > 0 {
		n := int64(len(s.randChunk))
		if remaining < n {
			n = remaining
		}
		written, err := w.Write(s.randChunk[:n])
		if err != nil {
			return
		}
		remaining -= int64(written)
	}
}

func (s *Server) handleSpeedtestUpload(w http.ResponseWriter, r *http.Request) {
	if _, err := s.authenticateAgentRequest(r); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	const maxUpload = int64(100 * 1024 * 1024)
	n, err := io.Copy(io.Discard, io.LimitReader(r.Body, maxUpload))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"bytes_received": n})
}

// --- OpenWrt Installer & Binary Distribution ---

func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, universalInstallScript)
}

func (s *Server) handleDownloadAgent(w http.ResponseWriter, r *http.Request) {
	filename := r.PathValue("filename")
	archMap := map[string]string{
		"speedhub-agent-linux-amd64": "speedhub-agent-linux-amd64",
		"speedhub-agent-linux-arm64": "speedhub-agent-linux-arm64",
		"speedhub-agent-linux-armv7": "speedhub-agent-linux-armv7",
		"owrt-agent-linux-amd64":     "speedhub-agent-linux-amd64",
		"owrt-agent-linux-arm64":     "speedhub-agent-linux-arm64",
		"owrt-agent-linux-armv7":     "speedhub-agent-linux-armv7",
	}
	targetFile, ok := archMap[filename]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unsupported agent binary"})
		return
	}
	binPath := filepath.Join(s.cfg.AgentsDir, targetFile)
	if _, err := os.Stat(binPath); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "agent binary not bundled: " + targetFile})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, binPath)
}

func (s *Server) handleDownloadOokla(w http.ResponseWriter, r *http.Request) {
	arch := r.PathValue("arch")
	upstreamMap := map[string]string{
		"x86_64":  "https://install.speedtest.net/app/cli/ookla-speedtest-1.2.0-linux-x86_64.tgz",
		"aarch64": "https://install.speedtest.net/app/cli/ookla-speedtest-1.2.0-linux-aarch64.tgz",
		"armhf":   "https://install.speedtest.net/app/cli/ookla-speedtest-1.2.0-linux-armhf.tgz",
	}
	upstreamURL, ok := upstreamMap[arch]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unsupported ookla arch"})
		return
	}

	cacheDir := filepath.Join(s.cfg.DataDir, "cache")
	cachePath := filepath.Join(cacheDir, "ookla-speedtest-1.2.0-linux-"+arch+".tgz")

	s.ooklaMu.Lock()
	if _, err := os.Stat(cachePath); err != nil {
		_ = os.MkdirAll(cacheDir, 0o755)
		client := &http.Client{Timeout: 60 * time.Second}
		resp, fetchErr := client.Get(upstreamURL)
		if fetchErr != nil || resp.StatusCode != http.StatusOK {
			if resp != nil {
				_ = resp.Body.Close()
			}
			s.ooklaMu.Unlock()
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "无法从 Ookla 官方源缓存测速程序"})
			return
		}
		tmpPath := cachePath + ".tmp"
		f, createErr := os.Create(tmpPath)
		if createErr != nil {
			_ = resp.Body.Close()
			s.ooklaMu.Unlock()
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "写入缓存失败"})
			return
		}
		_, copyErr := io.Copy(f, resp.Body)
		_ = resp.Body.Close()
		_ = f.Close()
		if copyErr != nil {
			_ = os.Remove(tmpPath)
			s.ooklaMu.Unlock()
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "下载 Ookla 程序中断"})
			return
		}
		_ = os.Rename(tmpPath, cachePath)
	}
	s.ooklaMu.Unlock()

	w.Header().Set("Content-Type", "application/gzip")
	http.ServeFile(w, r, cachePath)
}

// --- Admin API Handlers ---

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.store.ListNodes()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	results, err := s.store.ListResults("", 50)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	tok, _ := s.store.EnsureDefaultEnrollmentToken()

	onlineCount := 0
	var sumDown, sumUp, sumPing float64
	measuredCount := 0
	for i := range nodes {
		s.hub.EnrichNodeUpdateState(&nodes[i])
		if s.hub.IsConnected(nodes[i].ID) {
			nodes[i].Status = "online"
			onlineCount++
			if nodes[i].LatestResult != nil && nodes[i].LatestResult.Status == protocol.TaskSuccess {
				sumDown += nodes[i].LatestResult.DownloadMbps
				sumUp += nodes[i].LatestResult.UploadMbps
				sumPing += nodes[i].LatestResult.PingMs
				measuredCount++
			}
		} else {
			nodes[i].Status = "offline"
		}
	}

	avgDown, avgUp, avgPing := 0.0, 0.0, 0.0
	if measuredCount > 0 {
		avgDown = sumDown / float64(measuredCount)
		avgUp = sumUp / float64(measuredCount)
		avgPing = sumPing / float64(measuredCount)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"stats": map[string]any{
			"total_nodes":   len(nodes),
			"online_nodes":  onlineCount,
			"avg_download":  avgDown,
			"avg_upload":    avgUp,
			"avg_ping":      avgPing,
			"total_results": len(results),
		},
		"nodes":            nodes,
		"active_tasks":     s.hub.ActiveTasks(),
		"active_updates":   s.hub.ActiveUpdates(),
		"server_version":   ServerVersion,
		"results":          results,
		"enrollment_token": tok,
		"public_url":       s.detectPublicURL(r),
	})
}

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.store.ListNodes()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	for i := range nodes {
		s.hub.EnrichNodeUpdateState(&nodes[i])
		if s.hub.IsConnected(nodes[i].ID) {
			nodes[i].Status = "online"
		} else {
			nodes[i].Status = "offline"
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

func (s *Server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Name      string `json:"name"`
		GroupName string `json:"group_name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := s.store.UpdateNodeMeta(id, body.Name, body.GroupName); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.hub.DisconnectNode(id)
	if err := s.store.DeleteNode(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "节点不存在"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDispatchSpeedtest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeIDs    []string `json:"node_ids"`
		Engine     string   `json:"engine"`
		Interface  string   `json:"interface"`
		ServerID   string   `json:"server_id"`
		TimeoutSec int      `json:"timeout_sec"`
		Strategy   string   `json:"strategy"` // "parallel" | "staggered"
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的指令参数"})
		return
	}
	cmd := protocol.SpeedtestCommand{
		Engine:     body.Engine,
		Interface:  body.Interface,
		ServerID:   body.ServerID,
		TimeoutSec: body.TimeoutSec,
	}
	batchID, outcomes, err := s.hub.DispatchBatch(body.NodeIDs, cmd, body.Strategy)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"batch_id": batchID,
		"outcomes": outcomes,
	})
}

func (s *Server) handleActiveSpeedtests(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"active_tasks": s.hub.ActiveTasks()})
}

func (s *Server) handleDispatchAgentUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeIDs     []string `json:"node_ids"`
		AllOutdated bool     `json:"all_outdated"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无效的更新请求参数"})
		return
	}
	outcomes, err := s.hub.DispatchAgentUpdate(body.NodeIDs, body.AllOutdated)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"outcomes": outcomes})
}

func (s *Server) handleListResults(w http.ResponseWriter, r *http.Request) {
	nodeID := r.URL.Query().Get("node_id")
	limit := 100
	if q := r.URL.Query().Get("limit"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v > 0 {
			limit = v
		}
	}
	list, err := s.store.ListResults(nodeID, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": list})
}

func (s *Server) handleGetResult(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rec, err := s.store.GetResultByID(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "记录不存在"})
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *Server) handleGetEnrollmentToken(w http.ResponseWriter, r *http.Request) {
	tok, err := s.store.EnsureDefaultEnrollmentToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enrollment_token": tok,
		"public_url":       s.detectPublicURL(r),
	})
}

func (s *Server) handleRotateEnrollmentToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label        string `json:"label"`
		DefaultGroup string `json:"default_group"`
	}
	_ = decodeJSON(r, &body)
	tok, err := s.store.RotateEnrollmentToken(body.Label, body.DefaultGroup)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enrollment_token": tok,
		"public_url":       s.detectPublicURL(r),
	})
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := s.hub.SubscribeSSE()
	defer s.hub.UnsubscribeSSE(ch)

	// Send initial snapshot of active tasks & agent updates
	initData, _ := json.Marshal(protocol.UIEvent{
		Event: "init",
		Data: map[string]any{
			"active_tasks":   s.hub.ActiveTasks(),
			"active_updates": s.hub.ActiveUpdates(),
		},
	})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", initData)
	flusher.Flush()

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
