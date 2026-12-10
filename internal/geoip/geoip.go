package geoip

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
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

type inflightCall struct {
	done chan struct{}
	info Info
	ok   bool
}

// Resolver performs cached GeoIP and ISP lookups on the management server.
// Hybrid Strategy (Plan A):
//   - Mainland China IPs -> pconline (whois.pconline.com.cn) for exact province/city in Chinese
//   - Taiwan / HK / Macao / Overseas IPs -> ip-api.com (zh-CN) with api.ip.sb and ipwho.is fallback
type Resolver struct {
	client *http.Client

	mu       sync.Mutex
	cache    map[string]cacheEntry
	inflight map[string]*inflightCall

	pcMu   sync.Mutex
	pcLast time.Time
}

// NewResolver constructs a GeoIP resolver with in-memory TTL caching and singleflight deduplication.
func NewResolver() *Resolver {
	return &Resolver{
		client:   &http.Client{Timeout: 5 * time.Second},
		cache:    make(map[string]cacheEntry),
		inflight: make(map[string]*inflightCall),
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
// Only Mainland China's Big 3 carriers receive "ct"/"cm"/"cu"; Taiwan/HK/overseas carriers
// (such as Chunghwa Telecom, Taiwan Mobile, HKT, KT, NTT) stay "os".
func ClassifyISP(rawISP, rawAS string) (string, string) {
	combined := strings.ToLower(strings.TrimSpace(rawISP + " " + rawAS))

	// Explicit well-known Taiwan / HK / Global major carriers (must run before generic checks)
	switch {
	case hasASN(combined, "3462") || containsAny(combined, "chunghwa", "hinet", "中华电信", "中華電信"):
		return "中华电信 HiNet", "os"
	case hasASN(combined, "24158", "18041") || containsAny(combined, "taiwan mobile", "台湾大哥大", "台灣大哥大"):
		return "台湾大哥大", "os"
	case hasASN(combined, "9674", "4780") || containsAny(combined, "far eastone", "seednet", "远传电信", "遠傳電信"):
		return "远传电信", "os"
	case hasASN(combined, "4760") || containsAny(combined, "hong kong telecommunications", "pccw", "hkt limited", "香港电讯"):
		return "香港电讯 HKT", "os"
	case hasASN(combined, "9269") || containsAny(combined, "hong kong broadband", "hkbn", "香港宽频"):
		return "香港宽频 HKBN", "os"
	case hasASN(combined, "7473", "3758", "9506") || containsAny(combined, "singtel", "singapore telecom"):
		return "Singtel", "os"
	case hasASN(combined, "701", "702", "703", "22394") || containsAny(combined, "verizon"):
		return "Verizon", "os"
	case hasASN(combined, "5511", "3215") || containsAny(combined, "orange s.a", "orange france", "orange polska", "orange espagne", "france telecom") || hasWord(combined, "orange"):
		return "Orange", "os"
	case hasASN(combined, "1221", "4637") || containsAny(combined, "telstra"):
		return "Telstra", "os"
	case hasASN(combined, "7018", "20057", "2685") || containsAny(combined, "at&t", "att services", "att mobility", "att corp"):
		return "AT&T", "os"
	case hasASN(combined, "2914", "4713", "9607", "4716") || containsAny(combined, "nippon telegraph", "ntt communications", "ntt america", "ntt east", "ntt west", "ntt docomo") || hasWord(combined, "ntt"):
		return "NTT", "os"
	case hasASN(combined, "45102", "37963", "24429", "134963") || containsAny(combined, "alibaba", "aliyun", "alicloud", "阿里云"):
		return "阿里云", "os"
	case hasASN(combined, "906", "54574") || containsAny(combined, "dmit cloud", "dmit inc", "dmit.io") || hasWord(combined, "dmit"):
		return "DMIT", "os"
	case hasASN(combined, "31898") || containsAny(combined, "oracle cloud", "oracle corporation") || hasWord(combined, "oracle"):
		return "Oracle Cloud", "os"
	case hasASN(combined, "979", "209605") || containsAny(combined, "netlab"):
		return "NetLab", "os"
	}

	// Strict Mainland China Big 3 matching (never match bare "telecom" / "电信" / "mobile" / "移动")
	switch {
	case hasASN(combined, "4134", "4809", "4812", "4811", "4816", "23764", "141998") ||
		containsAny(combined, "china telecom", "chinatelecom", "chinanet", "ctcc", "中国电信"):
		return "中国电信", "ct"
	case hasASN(combined, "9808", "56040", "56041", "56042", "56044", "56046", "56047", "56048", "24400", "24444", "24445", "9394", "58453") ||
		containsAny(combined, "china mobile", "chinamobile", "cmcc", "cmnet", "中国移动", "china tietong", "中国铁通", "铁通"):
		return "中国移动", "cm"
	case hasASN(combined, "4837", "4808", "9929", "17621", "17622", "17623", "17816", "10099") ||
		containsAny(combined, "china unicom", "chinaunicom", "cncgroup", "china169", "中国联通", "中国网通"):
		return "中国联通", "cu"
	case hasASN(combined, "7641") || containsAny(combined, "中国广电", "china broadcasting", "cbn"):
		return "中国广电", "os"
	}

	name := strings.TrimSpace(rawISP)
	if name == "" {
		name = strings.TrimSpace(rawAS)
	}
	if name == "" {
		return "未知运营商", "os"
	}
	// Shorten common verbose corporate suffixes
	for _, suffix := range []string{
		" Co., Ltd.", " Co. Ltd.", " Co.,Ltd.", " Co., Ltd", " Co. Ltd",
		", Inc.", " Inc.", " Inc", ", LLC", " LLC", ", Ltd.", " Ltd.", " Ltd",
		" Limited", " Corporation", " Corp.", " Pte. Ltd.", " GmbH",
	} {
		name = strings.TrimSuffix(name, suffix)
	}
	if len([]rune(name)) > 22 {
		r := []rune(name)
		name = string(r[:22])
	}
	return strings.TrimSpace(name), "os"
}

// classifyMainlandPConlineISP extracts and normalizes ISP from a verified Mainland China pconline addr field
// (e.g. "湖南省长沙市 电信" -> ("中国电信", "ct")).
func classifyMainlandPConlineISP(addr string) (string, string) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", ""
	}
	parts := strings.Fields(addr)
	ispPart := addr
	if len(parts) >= 2 {
		ispPart = strings.Join(parts[1:], " ")
	}
	low := strings.ToLower(ispPart)
	switch {
	case containsAny(low, "电信", "chinatelecom", "chinanet"):
		return "中国电信", "ct"
	case containsAny(low, "移动", "铁通", "cmcc", "cmnet"):
		return "中国移动", "cm"
	case containsAny(low, "联通", "网通", "unicom"):
		return "中国联通", "cu"
	case containsAny(low, "广电"):
		return "中国广电", "os"
	case containsAny(low, "教育网", "cernet"):
		return "中国教育网", "os"
	case containsAny(low, "阿里云", "aliyun"):
		return "阿里云", "os"
	case containsAny(low, "腾讯云", "tencent"):
		return "腾讯云", "os"
	case containsAny(low, "华为云", "huawei"):
		return "华为云", "os"
	}
	if len(parts) < 2 {
		return "", ""
	}
	cleaned := strings.TrimSpace(strings.TrimSuffix(ispPart, "DNS服务器"))
	if cleaned == "" {
		return "", ""
	}
	if len([]rune(cleaned)) > 22 {
		r := []rune(cleaned)
		cleaned = string(r[:22])
	}
	return cleaned, "os"
}

// hasASN checks for exact "as<num>" token boundaries so "as4134" does not match "as41340".
func hasASN(s string, nums ...string) bool {
	for _, num := range nums {
		needle := "as" + num
		idx := 0
		for {
			pos := strings.Index(s[idx:], needle)
			if pos < 0 {
				break
			}
			start := idx + pos
			end := start + len(needle)
			prevOK := start == 0 || !isASCIIAlphaNum(s[start-1])
			nextOK := end == len(s) || !isASCIIDigit(s[end])
			if prevOK && nextOK {
				return true
			}
			idx = end
		}
	}
	return false
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || isASCIIDigit(b)
}

func hasWord(s, word string) bool {
	idx := 0
	for {
		pos := strings.Index(s[idx:], word)
		if pos < 0 {
			return false
		}
		start := idx + pos
		end := start + len(word)
		prevOK := start == 0 || !isASCIIAlphaNum(s[start-1])
		nextOK := end == len(s) || !isASCIIAlphaNum(s[end])
		if prevOK && nextOK {
			return true
		}
		idx = end
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func isMainlandProCode(code string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(code))
	if err != nil {
		return false
	}
	// GB/T 2260 Mainland China administrative codes: 110000 (Beijing) .. 659999 (Xinjiang).
	// Excludes 710000 (Taiwan), 810000 (Hong Kong), 820000 (Macao), 999999/0 (Overseas).
	return n >= 110000 && n <= 659999
}

// FormatRegion produces a concise Chinese region label with unified " · " separators,
// e.g. "中国 · 湖南 · 长沙", "中国 · 台湾 · 彰化", "中国 · 台湾 · 台北", "中国 · 香港 · 葵涌".
func FormatRegion(country, province, city string) string {
	country = strings.TrimSpace(country)
	province = strings.TrimSpace(province)
	city = strings.TrimSpace(city)

	lowAll := strings.ToLower(country + " " + province + " " + city)

	// Taiwan (prefer county/municipality like "彰化" or "台北", skip generic "台湾省" / "臺灣省 or 台灣省")
	if strings.Contains(lowAll, "taiwan") || containsAny(country+province, "台湾", "台灣", "臺灣") {
		sub := pickSpecificSubRegion(province, city, true, "taiwan", "台湾", "台灣", "臺灣")
		if sub != "" {
			return "中国 · 台湾 · " + sub
		}
		return "中国 · 台湾"
	}

	// Hong Kong
	if strings.Contains(lowAll, "hong kong") || strings.Contains(country, "香港") || strings.Contains(province, "香港") {
		sub := pickSpecificSubRegion(province, city, false, "hong kong", "香港")
		if sub != "" {
			return "中国 · 香港 · " + sub
		}
		return "中国 · 香港"
	}

	// Macao
	if strings.Contains(lowAll, "macao") || strings.Contains(lowAll, "macau") || strings.Contains(country, "澳门") || strings.Contains(country, "澳門") {
		sub := pickSpecificSubRegion(province, city, false, "macao", "macau", "澳门", "澳門")
		if sub != "" {
			return "中国 · 澳门 · " + sub
		}
		return "中国 · 澳门"
	}

	// Mainland China
	if country == "China" || country == "中国" {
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
		return "中国 · " + province + " · " + city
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

func pickSpecificSubRegion(province, city string, preferProvince bool, genericTokens ...string) string {
	isGeneric := func(val string) bool {
		v := strings.ToLower(strings.TrimSpace(val))
		if v == "" {
			return true
		}
		for _, tok := range genericTokens {
			if strings.Contains(v, tok) {
				return true
			}
		}
		return false
	}

	clean := func(val string) string {
		if isGeneric(val) {
			return ""
		}
		return trimRegionSuffix(strings.TrimSpace(val))
	}

	if preferProvince {
		if p := clean(province); p != "" {
			return p
		}
		return clean(city)
	}
	if c := clean(city); c != "" {
		return c
	}
	return clean(province)
}

func trimRegionSuffix(s string) string {
	for _, suf := range []string{"特别行政区", "壮族自治区", "回族自治区", "维吾尔自治区", "自治区", "省", "市", "县", "縣", "区", "區"} {
		if strings.HasSuffix(s, suf) && len([]rune(s)) > len([]rune(suf))+1 {
			return strings.TrimSuffix(s, suf)
		}
	}
	return s
}

func trimCNSuffix(s string) string {
	for _, suf := range []string{"省", "市", "壮族自治区", "回族自治区", "维吾尔自治区", "自治区", "特别行政区"} {
		if strings.HasSuffix(s, suf) && len(s) > len(suf) {
			return strings.TrimSuffix(s, suf)
		}
	}
	return s
}

// Lookup resolves a public IP to region and carrier with 12h caching and singleflight coalescing.
// Hybrid Plan A: Mainland China uses pconline for accurate Chinese province+city;
// Taiwan/HK/Macao/Overseas uses ip-api.com (zh-CN) with api.ip.sb and ipwho.is fallback.
func (r *Resolver) Lookup(ctx context.Context, ipStr string) (Info, bool) {
	ipStr = strings.TrimSpace(ipStr)
	if !IsPublicIP(ipStr) {
		return Info{}, false
	}

	r.mu.Lock()
	if ent, ok := r.cache[ipStr]; ok && time.Now().Before(ent.expiresAt) {
		r.mu.Unlock()
		return ent.info, ent.info.IP != ""
	}
	if call, busy := r.inflight[ipStr]; busy {
		r.mu.Unlock()
		select {
		case <-call.done:
			return call.info, call.ok
		case <-ctx.Done():
			return Info{}, false
		}
	}
	call := &inflightCall{done: make(chan struct{})}
	r.inflight[ipStr] = call
	r.mu.Unlock()

	var info Info
	var ok bool

	// Step 1: Try pconline first — if confirmed Mainland China, use its accurate Chinese province+city directly.
	if pcInfo, isMainland, pcOK := r.lookupPConline(ctx, ipStr); pcOK && isMainland && pcInfo.Region != "" {
		info = pcInfo
		ok = true
		// If pconline lacked an ISP token, enrich ISP from ip-api while keeping pconline's exact city.
		if info.ISP == "" {
			if fb, fbOK := r.lookupIPAPI(ctx, ipStr); fbOK && fb.ISP != "" {
				info.ISP = fb.ISP
				info.ISPCode = fb.ISPCode
			} else {
				info.ISP = "未知运营商"
				info.ISPCode = "os"
			}
		}
	} else {
		// Step 2: Taiwan / HK / Macao / Overseas (or pconline unavailable) -> ip-api.com (zh-CN) -> api.ip.sb -> ipwho.is
		info, ok = r.lookupIPAPI(ctx, ipStr)
		if !ok {
			info, ok = r.lookupIPSB(ctx, ipStr)
		}
		if !ok {
			info, ok = r.lookupIPWhoIs(ctx, ipStr)
		}
	}

	call.info = info
	call.ok = ok

	r.mu.Lock()
	if ok {
		r.cache[ipStr] = cacheEntry{info: info, expiresAt: time.Now().Add(12 * time.Hour)}
	} else {
		r.cache[ipStr] = cacheEntry{info: Info{}, expiresAt: time.Now().Add(2 * time.Minute)}
	}
	delete(r.inflight, ipStr)
	r.mu.Unlock()
	close(call.done)

	return info, ok
}

func (r *Resolver) lookupPConline(ctx context.Context, ipStr string) (Info, bool, bool) {
	// Gently pace distinct pconline calls to avoid HTTP 503 burst throttling when many nodes reconnect together.
	r.pcMu.Lock()
	if wait := 160*time.Millisecond - time.Since(r.pcLast); wait > 0 {
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			r.pcMu.Unlock()
			return Info{}, false, false
		}
	}
	r.pcLast = time.Now()
	r.pcMu.Unlock()

	endpoint := fmt.Sprintf("https://whois.pconline.com.cn/ipJson.jsp?ip=%s&json=true", ipStr)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Info{}, false, false
	}
	req.Header.Set("User-Agent", "SpeedHub-GeoIP/1.0")
	resp, err := r.client.Do(req)
	if err != nil {
		return Info{}, false, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Info{}, false, false
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if err != nil {
		return Info{}, false, false
	}
	decoded, err := io.ReadAll(transform.NewReader(bytes.NewReader(raw), simplifiedchinese.GB18030.NewDecoder()))
	if err != nil {
		decoded = raw
	}

	var data struct {
		IP      string `json:"ip"`
		Pro     string `json:"pro"`
		ProCode string `json:"proCode"`
		City    string `json:"city"`
		Addr    string `json:"addr"`
		Err     string `json:"err"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(decoded), &data); err != nil {
		return Info{}, false, false
	}
	if !isMainlandProCode(data.ProCode) || strings.TrimSpace(data.Pro) == "" {
		return Info{}, false, true
	}

	ispName, ispCode := classifyMainlandPConlineISP(data.Addr)
	return Info{
		IP:      ipStr,
		Country: "中国",
		Region:  FormatRegion("中国", data.Pro, data.City),
		ISP:     ispName,
		ISPCode: ispCode,
	}, true, true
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

func (r *Resolver) lookupIPSB(ctx context.Context, ipStr string) (Info, bool) {
	url := fmt.Sprintf("https://api.ip.sb/geoip/%s", ipStr)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Info{}, false
	}
	req.Header.Set("User-Agent", "SpeedHub-GeoIP/1.0")
	resp, err := r.client.Do(req)
	if err != nil {
		return Info{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Info{}, false
	}

	var data struct {
		Country         string `json:"country"`
		Region          string `json:"region"`
		City            string `json:"city"`
		ISP             string `json:"isp"`
		Organization    string `json:"organization"`
		ASN             int    `json:"asn"`
		ASNOrganization string `json:"asn_organization"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil || data.Country == "" {
		return Info{}, false
	}

	rawISP := data.ISP
	if rawISP == "" {
		rawISP = data.Organization
	}
	if rawISP == "" {
		rawISP = data.ASNOrganization
	}
	asStr := ""
	if data.ASN > 0 {
		asStr = fmt.Sprintf("AS%d %s", data.ASN, data.ASNOrganization)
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
