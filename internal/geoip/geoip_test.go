package geoip

import "testing"

func TestClassifyISP(t *testing.T) {
	cases := []struct {
		rawISP   string
		rawAS    string
		wantName string
		wantCode string
	}{
		{"ChinaNet Hunan Province Network", "AS4134 CHINANET-BACKBONE", "中国电信", "ct"},
		{"China Telecom", "", "中国电信", "ct"},
		{"China Mobile Communications Corporation", "AS9808 CMNET", "中国移动", "cm"},
		{"China Unicom Beijing Province Network", "AS4808", "中国联通", "cu"},
		{"Chunghwa Telecom Co., Ltd.", "AS3462 Data Communication Business Group", "中华电信 HiNet", "os"},
		{"Singapore Telecommunications Ltd", "AS7473 SINGTEL-AS-AP", "Singtel", "os"},
		{"Verizon Business", "AS701 UUNET", "Verizon", "os"},
		{"Orange S.A.", "AS5511 OPENTRANSIT", "Orange", "os"},
		{"Telstra Internet", "AS1221 ASN-TELSTRA", "Telstra", "os"},
		{"AT&T Services, Inc.", "AS7018 ATT-INTERNET4", "AT&T", "os"},
		{"NTT Communications Corporation", "AS2914 NTT-LTD-2914", "NTT", "os"},
		{"Alibaba (US) Technology Co., Ltd.", "AS45102 ALIBABA-CN-NET", "阿里云", "os"},
		{"DMIT Cloud Services", "AS906 DMIT-ASN", "DMIT", "os"},
		{"Oracle Corporation", "AS31898 ORACLE-BMC-31898", "Oracle Cloud", "os"},
		{"NetLab Global", "AS979 NETLAB-SDN", "NetLab", "os"},
		{"Taiwan Mobile Co., Ltd.", "AS24158", "台湾大哥大", "os"},
		{"Korea Telecom", "AS4766", "Korea Telecom", "os"},
		{"T-Mobile USA, Inc.", "AS21928", "T-Mobile USA", "os"},
		{"Cloudflare, Inc.", "AS13335 Cloudflare", "Cloudflare", "os"},
		{"Some Carrier", "AS41340", "Some Carrier", "os"},
	}
	for _, tc := range cases {
		gotName, gotCode := ClassifyISP(tc.rawISP, tc.rawAS)
		if gotName != tc.wantName || gotCode != tc.wantCode {
			t.Fatalf("ClassifyISP(%q, %q) = (%q, %q), want (%q, %q)", tc.rawISP, tc.rawAS, gotName, gotCode, tc.wantName, tc.wantCode)
		}
	}
}

func TestClassifyMainlandPConlineISP(t *testing.T) {
	cases := []struct {
		addr     string
		wantName string
		wantCode string
	}{
		{"湖南省长沙市 电信", "中国电信", "ct"},
		{"北京市 联通DNS服务器", "中国联通", "cu"},
		{"广东省深圳市 移动", "中国移动", "cm"},
		{"浙江省杭州市 阿里云", "阿里云", "os"},
	}
	for _, tc := range cases {
		gotName, gotCode := classifyMainlandPConlineISP(tc.addr)
		if gotName != tc.wantName || gotCode != tc.wantCode {
			t.Fatalf("classifyMainlandPConlineISP(%q) = (%q, %q), want (%q, %q)", tc.addr, gotName, gotCode, tc.wantName, tc.wantCode)
		}
	}
}

func TestMainlandProCode(t *testing.T) {
	if !isMainlandProCode("430000") || !isMainlandProCode("110000") || !isMainlandProCode("440000") {
		t.Fatal("expected Mainland province codes to match")
	}
	if isMainlandProCode("710000") || isMainlandProCode("810000") || isMainlandProCode("820000") || isMainlandProCode("999999") || isMainlandProCode("0") {
		t.Fatal("Taiwan/HK/Macao/Overseas codes must not be treated as Mainland")
	}
}

func TestFormatRegionAndPublicIP(t *testing.T) {
	cases := []struct {
		country  string
		province string
		city     string
		want     string
	}{
		{"中国", "湖南省", "长沙市", "中国 · 湖南 · 长沙"},
		{"中国", "北京市", "北京市", "中国 · 北京"},
		{"台湾", "彰化县", "大村", "中国 · 台湾 · 彰化"},
		{"台湾", "臺灣省 or 台灣省", "台北市", "中国 · 台湾 · 台北"},
		{"台湾", "", "", "中国 · 台湾"},
		{"香港", "葵青区", "葵涌", "中国 · 香港 · 葵涌"},
		{"Hong Kong", "Hong Kong", "Central", "中国 · 香港 · Central"},
		{"Hong Kong", "Hong Kong", "Hong Kong", "中国 · 香港"},
		{"日本", "东京都", "东京", "日本 · 东京"},
	}
	for _, tc := range cases {
		if got := FormatRegion(tc.country, tc.province, tc.city); got != tc.want {
			t.Fatalf("FormatRegion(%q, %q, %q) = %q, want %q", tc.country, tc.province, tc.city, got, tc.want)
		}
	}

	if IsPublicIP("10.10.10.11") || IsPublicIP("192.168.1.1") || IsPublicIP("198.18.0.1") || IsPublicIP("100.64.1.2") {
		t.Fatal("private/fake IPs must not be treated as public")
	}
	if !IsPublicIP("118.249.40.184") || !IsPublicIP("125.230.69.233") {
		t.Fatal("expected public IPs to be accepted")
	}
}
