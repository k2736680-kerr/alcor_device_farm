package hostcommand

import "testing"

func TestReportedHostAddressAcceptsOnlyIP(t *testing.T) {
	address, err := reportedHostAddress(map[string]any{"address": "10.0.30.7"})
	if err != nil || address != "10.0.30.7" {
		t.Fatalf("address=%q error=%v", address, err)
	}
	if _, err := reportedHostAddress(map[string]any{"address": "worker-06"}); err == nil {
		t.Fatal("hostname must be rejected")
	}
	address, err = reportedHostAddress(map[string]any{})
	if err != nil || address != "" {
		t.Fatalf("missing address=%q error=%v", address, err)
	}
}

func TestInferHostAddressFromDevicesUsesSharedADBHost(t *testing.T) {
	address := inferHostAddressFromDevices([]DiscoveredDevice{
		{Serial: "pending-device"},
		{Serial: "10.0.30.7:32769", Connection: map[string]any{"adb_endpoint": "10.0.30.7:32769"}},
	})
	if address != "10.0.30.7" {
		t.Fatalf("address=%q", address)
	}
	if inferHostAddressFromDevices([]DiscoveredDevice{
		{Serial: "10.0.30.7:32769"},
		{Serial: "10.0.30.55:32801"},
	}) != "" {
		t.Fatal("mixed device hosts must not rewrite the registered address")
	}
}

func TestRewriteHostNameAndConventionalPoolFollowAddress(t *testing.T) {
	if got := rewriteHostNameForAddress("安卓宿主机 - 10.0.30.171", "10.0.30.171", "10.0.30.7"); got != "安卓宿主机 - 10.0.30.7" {
		t.Fatalf("name=%q", got)
	}
	if got := rewriteHostNameForAddress("worker-06", "10.0.30.171", "10.0.30.7"); got != "worker-06" {
		t.Fatalf("custom name=%q", got)
	}
	if conventionalPoolName("android", "10.0.30.7") != "android-10.0.30.7" {
		t.Fatal("android pool name")
	}
	stale := staleHostAddresses("10.0.30.171", "安卓宿主机 - 10.0.30.171", "10.0.30.7")
	if len(stale) != 1 || stale[0] != "10.0.30.171" {
		t.Fatalf("stale=%v", stale)
	}
}

func TestReportedSessionFenceEndpointRequiresMacOSAndHTTPSOffHost(t *testing.T) {
	macOS := "macos"
	tests := []struct {
		name     string
		value    any
		hostOS   *string
		accepted bool
	}{
		{name: "loopback HTTP", value: "http://127.0.0.1:4810/", hostOS: &macOS, accepted: true},
		{name: "remote HTTPS", value: "https://ios-host.internal.example/fence/", hostOS: &macOS, accepted: true},
		{name: "remote HTTP", value: "http://192.0.2.10:4810", hostOS: &macOS},
		{name: "credentials", value: "https://user:secret@ios-host.internal.example", hostOS: &macOS},
		{name: "query", value: "https://ios-host.internal.example?token=secret", hostOS: &macOS},
		{name: "non macOS", value: "https://ios-host.internal.example", hostOS: nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			value, err := reportedSessionFenceEndpoint(map[string]any{"session_fence_endpoint": test.value}, test.hostOS)
			if test.accepted {
				if err != nil || value == nil || (*value)[len(*value)-1:] == "/" {
					t.Fatalf("endpoint=%v error=%v", value, err)
				}
			} else if err == nil {
				t.Fatalf("endpoint must be rejected: %v", value)
			}
		})
	}
}
