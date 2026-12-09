package agent

import "testing"

func TestExtractPublicIPv4(t *testing.T) {
	cases := []struct {
		body string
		want string
	}{
		{"113.246.82.194\n", "113.246.82.194"},
		{`{"ip":"120.87.34.8"}`, "120.87.34.8"},
		{"Current IP Address: 120.87.34.8", "120.87.34.8"},
		{`{"ip":"120.87.34.8","pro":"广东省","addr":"广东省韶关市 联通"}`, "120.87.34.8"},
		{"198.18.0.1", ""},
		{"10.10.10.11", ""},
		{"100.64.0.5", ""},
		{"local 192.168.1.1 public 125.230.69.233", "125.230.69.233"},
	}
	for _, tc := range cases {
		if got := extractPublicIPv4(tc.body); got != tc.want {
			t.Fatalf("extractPublicIPv4(%q) = %q, want %q", tc.body, got, tc.want)
		}
	}
}

func TestIsTunnelInterface(t *testing.T) {
	if !IsTunnelInterface("utun") || !IsTunnelInterface("tun0") || !IsTunnelInterface("wg0") || !IsTunnelInterface("mihomo0") {
		t.Fatal("expected tunnel interfaces to be detected")
	}
	if IsTunnelInterface("br-lan") || IsTunnelInterface("pppoe-wan") || IsTunnelInterface("eth0") || IsTunnelInterface("ens3") {
		t.Fatal("physical/pppoe interfaces must not be classified as tunnel interfaces")
	}
}
