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

func TestFormatRegionAndPublicIP(t *testing.T) {
	if r := FormatRegion("中国", "湖南省", "长沙市"); r != "中国 · 湖南 长沙" {
		t.Fatalf("unexpected CN region: %q", r)
	}
	if r := FormatRegion("中国", "北京市", "北京市"); r != "中国 · 北京" {
		t.Fatalf("unexpected BJ region: %q", r)
	}
	if r := FormatRegion("Hong Kong", "Hong Kong", "Central"); r != "中国香港" {
		t.Fatalf("unexpected HK region: %q", r)
	}
	if IsPublicIP("10.10.10.11") || IsPublicIP("192.168.1.1") || IsPublicIP("198.18.0.1") || IsPublicIP("100.64.1.2") {
		t.Fatal("private/fake IPs must not be treated as public")
	}
	if !IsPublicIP("113.246.82.194") {
		t.Fatal("expected public IP to be accepted")
	}
}
