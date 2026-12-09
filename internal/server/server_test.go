package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"openwrt-speedhub/internal/hub"
	"openwrt-speedhub/internal/protocol"
	"openwrt-speedhub/internal/store"
)

func TestServerRoutesAndAuthFlow(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	h := hub.New(st)
	srv, err := New(Config{
		ListenAddr: ":0",
		DataDir:    dir,
		AgentsDir:  dir,
		AdminUser:  "admin",
		AdminPass:  "test-pass-123",
		PublicURL:  "https://speed.example.com",
	}, st, h)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}

	router := srv.Routes()

	// 1. Health check
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/healthz expected 200, got %d", rec.Code)
	}

	// 2. Install script endpoint
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/install.sh", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "speedhub-agent") || !strings.Contains(rec.Body.String(), "systemd") {
		t.Fatalf("/install.sh unexpected response code=%d", rec.Code)
	}

	// 3. Unauthenticated admin route blocked
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("/api/v1/overview expected 401 without cookie, got %d", rec.Code)
	}

	// 4. Login and access overview
	loginBody := bytes.NewBufferString(`{"username":"admin","password":"test-pass-123"}`)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", loginBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("login expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie after login")
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/overview", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated /api/v1/overview expected 200, got %d", rec.Code)
	}

	// 5. Agent enrollment + HTTP fallback result report
	tok, err := st.EnsureDefaultEnrollmentToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	regPayload, _ := json.Marshal(protocol.RegisterRequest{
		EnrollmentToken: tok.Token,
		Name:            "Ubuntu-Node",
		OSType:          "linux",
		OSInfo:          "Ubuntu 24.04 LTS",
		Arch:            "x86_64",
		HasOokla:        true,
	})
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/agent/register", bytes.NewReader(regPayload)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("agent register expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var regResp protocol.RegisterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &regResp); err != nil {
		t.Fatalf("unmarshal register response: %v", err)
	}

	reportPayload, _ := json.Marshal(protocol.SpeedtestResult{
		TaskID:       "tsk_http_001",
		Status:       protocol.TaskSuccess,
		Engine:       protocol.EngineOokla,
		DownloadMbps: 888.8,
		UploadMbps:   99.9,
		PingMs:       10.2,
	})
	repReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/report", bytes.NewReader(reportPayload))
	repReq.Header.Set("X-Node-ID", regResp.NodeID)
	repReq.Header.Set("X-Node-Secret", regResp.NodeSecret)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, repReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent report expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}
