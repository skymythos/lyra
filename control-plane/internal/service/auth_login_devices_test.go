package service

import "testing"

func TestBuildDeviceMetadataHashesStableIDAndBoundsUserAgent(t *testing.T) {
	ua := ""
	for i := 0; i < 600; i++ {
		ua += "a"
	}
	got := buildDeviceMetadata(ua, "203.0.113.8", "550e8400-e29b-41d4-a716-446655440000")
	if len(got.UserAgent) != 512 {
		t.Fatalf("len(UserAgent) = %d, want 512", len(got.UserAgent))
	}
	if got.DeviceKeyHash == "" || got.DeviceKeyHash == "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("DeviceKeyHash = %q, want non-empty irreversible value", got.DeviceKeyHash)
	}
	if got.ClientIP != "203.0.113.8" {
		t.Fatalf("ClientIP = %q", got.ClientIP)
	}
}

func TestLoginDeviceViewParsesLabelsAndMasksIP(t *testing.T) {
	got := toLoginDeviceView(
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/150.0.0.0 Safari/537.36",
		"203.0.113.8",
	)
	if got.Device != "macOS" || got.Browser != "Chrome 150" {
		t.Fatalf("view = %#v", got)
	}
	if got.IP != "203.0.113.*" {
		t.Fatalf("masked IP = %q", got.IP)
	}

	ipv6 := maskClientIP("2001:db8:1234:5678:9abc:def0:1111:2222")
	if ipv6 != "2001:db8:1234:5678::/64" {
		t.Fatalf("masked IPv6 = %q", ipv6)
	}
}
