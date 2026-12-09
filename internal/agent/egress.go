package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"openwrt-speedhub/internal/protocol"
)

// EgressProbeResult summarizes direct, tunnel/proxy, and per-interface public IPv4 egress addresses.
type EgressProbeResult struct {
	DirectIP       string
	ProxyIP        string
	IfacePublicIPs map[string]string
}

// Verified China-domestic IPv4 echo endpoints (commonly in geosite:cn direct rules).
var cnDirectIPEndpoints = []string{
	"https://myip.ipip.net/ip",
	"https://ddns.oray.com/checkip",
	"https://whois.pconline.com.cn/ipJson.jsp?json=true",
	"http://ip.3322.net",
}

// Verified global IPv4 echo endpoints (typically traverse proxy/utun on split-tunnel routers).
var globalIPEndpoints = []string{
	"https://api.ipify.org",
	"https://icanhazip.com",
	"https://checkip.amazonaws.com",
}

var reIPv4Token = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b`)

// IsTunnelInterface reports whether an interface name looks like a VPN/TUN proxy overlay rather than physical WAN/LAN.
func IsTunnelInterface(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" || strings.HasPrefix(n, "pppoe") {
		return false
	}
	prefixes := []string{"utun", "tun", "tap", "wg", "tailscale", "mihomo", "clash", "sing", "warp", "zt", "ovpn", "meta"}
	for _, p := range prefixes {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

// ProbeDirectPublicIP preserves compatibility for callers that only want the primary direct IP.
func ProbeDirectPublicIP(parent context.Context) string {
	res := ProbeAllEgress(parent, DiscoverInterfaces())
	if res.DirectIP != "" {
		return res.DirectIP
	}
	return res.ProxyIP
}

// ProbeAllEgress concurrently probes CN-direct, global, and per-interface public IPv4 exits.
// On Linux/OpenWrt, per-interface probes use SO_BINDTODEVICE + raw-IP DoH (223.5.5.5 / 1.1.1.1)
// so physical interfaces like br-lan / eth0 / pppoe-wan bypass utun default routes and fake-ip DNS.
func ProbeAllEgress(parent context.Context, ifaces []protocol.NetInterface) EgressProbeResult {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()

	var (
		mu             sync.Mutex
		wg             sync.WaitGroup
		unboundCN      string
		unboundGlobal  string
		ifacePublicIPs = make(map[string]string)
	)

	// 1. Unbound CN-direct probe (captures Rule-mode split-tunnel direct egress)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if ip := probeEndpoints(ctx, "", cnDirectIPEndpoints, true); ip != "" {
			mu.Lock()
			unboundCN = ip
			mu.Unlock()
		}
	}()

	// 2. Unbound Global probe (captures tunnel/proxy egress even if WSS itself goes direct)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if ip := probeEndpoints(ctx, "", globalIPEndpoints, false); ip != "" {
			mu.Lock()
			unboundGlobal = ip
			mu.Unlock()
		}
	}()

	// 3. Per-interface SO_BINDTODEVICE probes (captures underlay br-lan / multi-WAN vs utun/wg0)
	var physIfaces, tunIfaces []string
	for _, ifc := range ifaces {
		if IsTunnelInterface(ifc.Name) {
			tunIfaces = append(tunIfaces, ifc.Name)
		} else {
			physIfaces = append(physIfaces, ifc.Name)
		}
	}

	probeList := make([]string, 0, 4)
	for _, n := range physIfaces {
		if len(probeList) < 3 {
			probeList = append(probeList, n)
		}
	}
	for _, n := range tunIfaces {
		if len(probeList) < 4 {
			probeList = append(probeList, n)
		}
	}

	for _, ifName := range probeList {
		name := ifName
		isTun := IsTunnelInterface(name)
		wg.Add(1)
		go func() {
			defer wg.Done()
			var ip string
			if isTun {
				ip = probeEndpoints(ctx, name, globalIPEndpoints, false)
			} else {
				ip = probeEndpoints(ctx, name, cnDirectIPEndpoints, true)
				if ip == "" {
					ip = probeEndpoints(ctx, name, globalIPEndpoints, false)
				}
			}
			if ip != "" {
				mu.Lock()
				ifacePublicIPs[name] = ip
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	// Synthesize DirectIP (physical/CN) vs ProxyIP (tunnel/global or secondary WAN)
	var physIPs, tunIPs []string
	seenPhys := make(map[string]bool)
	for _, name := range physIfaces {
		if ip := ifacePublicIPs[name]; ip != "" && !seenPhys[ip] {
			seenPhys[ip] = true
			physIPs = append(physIPs, ip)
		}
	}
	seenTun := make(map[string]bool)
	for _, name := range tunIfaces {
		if ip := ifacePublicIPs[name]; ip != "" && !seenTun[ip] {
			seenTun[ip] = true
			tunIPs = append(tunIPs, ip)
		}
	}

	proxyIP := ""
	if len(tunIPs) > 0 {
		proxyIP = tunIPs[0]
	} else if unboundGlobal != "" {
		proxyIP = unboundGlobal
	}

	directIP := ""
	for _, ip := range physIPs {
		if ip != proxyIP {
			directIP = ip
			break
		}
	}
	if directIP == "" && unboundCN != "" && unboundCN != proxyIP {
		directIP = unboundCN
	}
	if directIP == "" && len(physIPs) > 0 {
		directIP = physIPs[0]
	}
	if directIP == "" && unboundCN != "" {
		directIP = unboundCN
	}
	if directIP == "" {
		directIP = proxyIP
	}

	// If proxyIP equals directIP, check for a second distinct physical WAN (multi-WAN)
	if proxyIP == "" || proxyIP == directIP {
		proxyIP = ""
		for _, ip := range physIPs {
			if ip != directIP {
				proxyIP = ip
				break
			}
		}
		if proxyIP == "" && unboundGlobal != "" && unboundGlobal != directIP {
			proxyIP = unboundGlobal
		}
	}

	// Back-fill single-tunnel / single-physical interface PublicIP mapping when unbound probe succeeded
	if len(tunIfaces) == 1 && ifacePublicIPs[tunIfaces[0]] == "" && proxyIP != "" && proxyIP != directIP {
		ifacePublicIPs[tunIfaces[0]] = proxyIP
	}
	if len(physIfaces) == 1 && ifacePublicIPs[physIfaces[0]] == "" && directIP != "" {
		ifacePublicIPs[physIfaces[0]] = directIP
	}

	return EgressProbeResult{
		DirectIP:       directIP,
		ProxyIP:        proxyIP,
		IfacePublicIPs: ifacePublicIPs,
	}
}

func probeEndpoints(parent context.Context, ifaceName string, endpoints []string, preferCN bool) string {
	bindCtrl := dialerControlBindDevice(ifaceName)
	baseDialer := &net.Dialer{
		Timeout: 3500 * time.Millisecond,
		Control: bindCtrl,
	}

	var transport *http.Transport
	if ifaceName != "" && bindCtrl != nil {
		// When bound to a specific interface on Linux/OpenWrt, resolve via raw-IP DoH
		// bound to that same interface so Clash/Mihomo fake-ip (198.18.0.0/15) and
		// port-53 DNS redirects cannot hijack the lookup.
		transport = &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				if ip := net.ParseIP(host); ip != nil {
					return baseDialer.DialContext(ctx, "tcp4", addr)
				}
				resolved := resolveHostIPv4Bound(ctx, ifaceName, host, preferCN)
				if resolved == "" {
					return nil, fmt.Errorf("resolve %s via %s failed", host, ifaceName)
				}
				return baseDialer.DialContext(ctx, "tcp4", net.JoinHostPort(resolved, port))
			},
		}
	} else {
		transport = &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return baseDialer.DialContext(ctx, "tcp4", addr)
			},
		}
	}

	client := &http.Client{
		Timeout:   4 * time.Second,
		Transport: transport,
	}

	for _, endpoint := range endpoints {
		reqCtx, cancel := context.WithTimeout(parent, 4*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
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
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		if ip := extractPublicIPv4(string(body)); ip != "" {
			return ip
		}
	}
	return ""
}

// resolveHostIPv4Bound resolves host to a real public IPv4 using raw-IP DoH bound to ifaceName
// (AliDNS 223.5.5.5:443 / Cloudflare 1.1.1.1:443), falling back to bound UDP DNS.
func resolveHostIPv4Bound(parent context.Context, ifaceName, host string, preferCN bool) string {
	dohServers := []string{
		"https://223.5.5.5/resolve?name=" + url.QueryEscape(host) + "&type=A",
		"https://1.1.1.1/dns-query?name=" + url.QueryEscape(host) + "&type=A",
	}
	udpServers := []string{"223.5.5.5:53", "119.29.29.29:53", "1.1.1.1:53"}
	if !preferCN {
		dohServers = []string{
			"https://1.1.1.1/dns-query?name=" + url.QueryEscape(host) + "&type=A",
			"https://223.5.5.5/resolve?name=" + url.QueryEscape(host) + "&type=A",
		}
		udpServers = []string{"1.1.1.1:53", "8.8.8.8:53", "223.5.5.5:53"}
	}

	bindCtrl := dialerControlBindDevice(ifaceName)
	dialer := &net.Dialer{
		Timeout: 2500 * time.Millisecond,
		Control: bindCtrl,
	}
	dohClient := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, "tcp4", addr)
			},
		},
	}

	for _, dohURL := range dohServers {
		reqCtx, cancel := context.WithTimeout(parent, 2500*time.Millisecond)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, dohURL, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("Accept", "application/dns-json")
		resp, err := dohClient.Do(req)
		if err != nil {
			cancel()
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		_ = resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		var doc struct {
			Answer []struct {
				Type int    `json:"type"`
				Data string `json:"data"`
			} `json:"Answer"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			continue
		}
		for _, ans := range doc.Answer {
			if ans.Type == 1 && isPublicIPv4(strings.TrimSpace(ans.Data)) {
				return strings.TrimSpace(ans.Data)
			}
		}
	}

	// Fallback: direct UDP DNS bound to ifaceName
	for _, srv := range udpServers {
		resolver := &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "udp4", srv)
			},
		}
		rctx, cancel := context.WithTimeout(parent, 2*time.Second)
		ips, err := resolver.LookupIP(rctx, "ip4", host)
		cancel()
		if err != nil {
			continue
		}
		for _, ip := range ips {
			if isPublicIPv4(ip.String()) {
				return ip.String()
			}
		}
	}
	return ""
}

func extractPublicIPv4(body string) string {
	trimmed := strings.TrimSpace(body)
	if isPublicIPv4(trimmed) {
		return trimmed
	}
	for _, match := range reIPv4Token.FindAllString(trimmed, 8) {
		if isPublicIPv4(match) {
			return match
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
