package agent

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// directIPEndpoints tries China-domestic endpoints first (so split-tunneling routers with utun
// resolve their true local broadband egress IP), then falls back to global IPv4 echo endpoints.
var directIPEndpoints = []string{
	"https://4.ipw.cn",
	"https://ip.3322.net",
	"https://api.ipify.org",
	"https://icanhazip.com",
}

// ProbeDirectPublicIP discovers the host's direct public IPv4 address.
func ProbeDirectPublicIP(parent context.Context) string {
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	client := &http.Client{
		Timeout: 4 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, "tcp4", addr)
			},
			DisableKeepAlives: true,
		},
	}

	for _, endpoint := range directIPEndpoints {
		ctx, cancel := context.WithTimeout(parent, 4*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "SpeedHub-Agent/"+AgentVersion)
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		candidate := strings.TrimSpace(string(body))
		if isPublicIPv4(candidate) {
			return candidate
		}
	}
	return ""
}

func isPublicIPv4(s string) bool {
	ip := net.ParseIP(s)
	if ip == nil {
		return false
	}
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	if v4.IsLoopback() || v4.IsPrivate() || v4.IsLinkLocalUnicast() || v4.IsMulticast() || v4.IsUnspecified() {
		return false
	}
	// CGNAT 100.64.0.0/10
	if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return false
	}
	// Clash/Mihomo fake-ip 198.18.0.0/15
	if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
		return false
	}
	return true
}
