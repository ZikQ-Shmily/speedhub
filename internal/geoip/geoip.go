package geoip

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Info describes resolved geographic region and carrier metadata for a public IP.
type Info struct {
	IP      string
	Country string
	Region  string
	ISP     string
	ISPCode string // "ct" | "cm" | "cu" | "os"
}

type cacheEntry struct {
	info      Info
	expiresAt time.Time
}

// Resolver performs cached GeoIP and ISP lookups on the management server.
type Resolver struct {
	client *http.Client

	mu    sync.RWMutex
	cache map[string]cacheEntry
}

// NewResolver constructs a GeoIP resolver with in-memory TTL caching.
func NewResolver() *Resolver {
	return &Resolver{
		client: &http.Client{Timeout: 5 * time.Second},
		cache:  make(map[string]cacheEntry),
	}
}

// IsPublicIP returns true if ipStr is a valid globally routable IP address
// (excluding loopback, RFC1918, CGNAT, link-local, and Clash 198.18.0.0/15 fake-ip range).
func IsPublicIP(ipStr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		// Carrier-Grade NAT 100.64.0.0/10
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return false
		}
		// Benchmark / Clash fake-ip 198.18.0.0/15
		if v4[0] == 198 && (v4[1] == 18 || v4[1] == 19) {
			return false
		}
	}
	return true
}

// ClassifyISP normalizes raw ISP/ASN strings into Chinese display names and carrier codes.
func ClassifyISP(rawISP, rawAS string) (string, string) {
	combined := strings.ToLower(strings.TrimSpace(rawISP + " " + rawAS))
	switch {
	case containsAny(combined, "telecom", "chinanet", "chinatelecom", "ctcc", "电信", "as4134", "as4809", "as23764"):
		return "中国电信", "ct"
	case containsAny(combined, "china mobile", "cmcc", "cmnet", "移动", "tietong", "铁通", "as9808", "as56040", "as56041", "as56046", "as56048", "as24400"):
		return "中国移动", "cm"
	case containsAny(combined, "unicom", "cncgroup", "china169", "联通", "网通", "as4837", "as4808", "as9929", "as17621", "as17622", "as17623"):
		return "中国联通", "cu"
	case containsAny(combined, "广电", "cbn", "broadcast", "as7641"):
		return "中国广电", "os"
	}

	name := strings.TrimSpace(rawISP)
	if name == "" {
		name = strings.TrimSpace(rawAS)
	}
	if name == "" {
		return "未知运营商", "os"
	}
	// Shorten common verbose suffixes
	for _, suffix := range []string{", Inc.", " Inc.", " Inc", ", LLC", " LLC", " Ltd.", " Ltd", " Limited", " Corporation", " Corp."} {
		name = strings.TrimSuffix(name, suffix)
	}
	if len([]rune(name)) > 22 {
		r := []rune(name)
		name = string(r[:22])
	}
	return strings.TrimSpace(name), "os"
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// FormatRegion produces a concise Chinese region label like "中国 · 湖南 长沙" or "中国香港".
func FormatRegion(country, province, city string) string {
	country = strings.TrimSpace(country)
	province = strings.TrimSpace(province)
	city = strings.TrimSpace(city)

	// Normalize special regions
	lowAll := strings.ToLower(country + " " + province + " " + city)
	if strings.Contains(lowAll, "hong kong") || strings.Contains(country, "香港") || strings.Contains(province, "香港") {
		return "中国香港"
	}
	if strings.Contains(lowAll, "taiwan") || strings.Contains(country, "台湾") || strings.Contains(province, "台湾") {
		return "中国台湾"
	}
	if strings.Contains(lowAll, "macao") || strings.Contains(lowAll, "macau") || strings.Contains(country, "澳门") {
		return "中国澳门"
	}

	if country == "China" || country == "中国" {
		country = "中国"
		province = trimCNSuffix(province)
		city = trimCNSuffix(city)
		if province == "" && city == "" {
			return "中国"
		}
		if province == "" {
			return "中国 · " + city
		}
		if city == "" || strings.EqualFold(province, city) {
			return "中国 · " + province
		}
		return "中国 · " + province + " " + city
	}

	if country == "" {
		if city != "" {
			return city
		}
		return province
	}
	if city != "" && !strings.EqualFold(country, city) {
		return country + " · " + city
	}
	if province != "" && !strings.EqualFold(country, province) {
		return country + " · " + province
	}
	return country
}

func trimCNSuffix(s string) string {
	for _, suf := range []string{"省", "市", "壮族自治区", "回族自治区", "维吾尔自治区", "自治区", "特别行政区"} {
		if strings.HasSuffix(s, suf) && len(s) > len(suf) {
			return strings.TrimSuffix(s, suf)
		}
	}
	return s
}

// Lookup resolves a public IP to region and carrier with 12h caching and dual-provider fallback.
func (r *Resolver) Lookup(ctx context.Context, ipStr string) (Info, bool) {
	ipStr = strings.TrimSpace(ipStr)
	if !IsPublicIP(ipStr) {
		return Info{}, false
	}

	r.mu.RLock()
	if ent, ok := r.cache[ipStr]; ok && time.Now().Before(ent.expiresAt) {
		r.mu.RUnlock()
		return ent.info, ent.info.IP != ""
	}
	r.mu.RUnlock()

	info, ok := r.lookupIPAPI(ctx, ipStr)
	if !ok {
		info, ok = r.lookupIPWhoIs(ctx, ipStr)
	}

	r.mu.Lock()
	if ok {
		r.cache[ipStr] = cacheEntry{info: info, expiresAt: time.Now().Add(12 * time.Hour)}
	} else {
		r.cache[ipStr] = cacheEntry{info: Info{}, expiresAt: time.Now().Add(2 * time.Minute)}
	}
	r.mu.Unlock()

	return info, ok
}

func (r *Resolver) lookupIPAPI(ctx context.Context, ipStr string) (Info, bool) {
	url := fmt.Sprintf("http://ip-api.com/json/%s?lang=zh-CN&fields=status,country,regionName,city,isp,org,as,query", ipStr)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Info{}, false
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return Info{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Info{}, false
	}

	var data struct {
		Status     string `json:"status"`
		Country    string `json:"country"`
		RegionName string `json:"regionName"`
		City       string `json:"city"`
		ISP        string `json:"isp"`
		Org        string `json:"org"`
		AS         string `json:"as"`
		Query      string `json:"query"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil || data.Status != "success" {
		return Info{}, false
	}

	rawISP := data.ISP
	if rawISP == "" {
		rawISP = data.Org
	}
	ispName, ispCode := ClassifyISP(rawISP, data.AS)
	return Info{
		IP:      ipStr,
		Country: data.Country,
		Region:  FormatRegion(data.Country, data.RegionName, data.City),
		ISP:     ispName,
		ISPCode: ispCode,
	}, true
}

func (r *Resolver) lookupIPWhoIs(ctx context.Context, ipStr string) (Info, bool) {
	url := fmt.Sprintf("https://ipwho.is/%s", ipStr)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Info{}, false
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return Info{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Info{}, false
	}

	var data struct {
		Success    bool   `json:"success"`
		Country    string `json:"country"`
		Region     string `json:"region"`
		City       string `json:"city"`
		Connection struct {
			ASN int    `json:"asn"`
			Org string `json:"org"`
			ISP string `json:"isp"`
		} `json:"connection"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil || !data.Success {
		return Info{}, false
	}

	rawISP := data.Connection.ISP
	if rawISP == "" {
		rawISP = data.Connection.Org
	}
	asStr := ""
	if data.Connection.ASN > 0 {
		asStr = fmt.Sprintf("AS%d", data.Connection.ASN)
	}
	ispName, ispCode := ClassifyISP(rawISP, asStr)
	return Info{
		IP:      ipStr,
		Country: data.Country,
		Region:  FormatRegion(data.Country, data.Region, data.City),
		ISP:     ispName,
		ISPCode: ispCode,
	}, true
}
