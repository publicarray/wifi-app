package main

import "testing"

func TestDetectIssues(t *testing.T) {
	cases := []struct {
		name string
		net  Network
		want int
	}{
		{"neighbour is not judged", Network{SSID: "Other", BestSignal: -90,
			AccessPoints: []AccessPoint{{Band: "2.4GHz", Channel: 3}}}, 0},
		{"connected network", Network{SSID: "Mine", BestSignal: -90,
			AccessPoints: []AccessPoint{{Band: "2.4GHz", Channel: 3}}}, 2},
		{"connected hidden network, by BSSID", Network{BestSignal: -90,
			AccessPoints: []AccessPoint{{BSSID: "AA:BB:CC:00:00:01", Band: "5GHz", Channel: 36}}}, 1},
		{"other SSID on a managed AP", Network{SSID: "Guest", BestSignal: -50,
			AccessPoints: []AccessPoint{{Band: "2.4GHz", Channel: 3, UniFiDeviceID: "a"}}}, 1},
		{"6 GHz channel 5 is not 2.4 GHz channel 5", Network{SSID: "Mine", BestSignal: -50, Channel: 5,
			AccessPoints: []AccessPoint{{Band: "6GHz", Channel: 5}}}, 0},
		{"weaker AP on a bad channel", Network{SSID: "Mine", BestSignal: -50, Channel: 6,
			AccessPoints: []AccessPoint{{Band: "2.4GHz", Channel: 6}, {Band: "2.4GHz", Channel: 9}, {Band: "2.4GHz", Channel: 9}}}, 1},
		{"mixed security is always reported", Network{SSID: "Other", BestSignal: -50,
			AccessPoints: []AccessPoint{{Security: "Open"}, {Security: "WPA2"}}}, 1},
	}
	for _, c := range cases {
		detectIssues(&c.net, "Mine", "aa:bb:cc:00:00:01")
		if len(c.net.IssueMessages) != c.want || c.net.HasIssues != (c.want > 0) {
			t.Errorf("%s: issues = %q, want %d", c.name, c.net.IssueMessages, c.want)
		}
	}
}

func TestStickyClient(t *testing.T) {
	ws := &WiFiService{
		clientStats: ClientStats{Connected: true, SSID: "Mine", BSSID: "a", Signal: -82},
		networks: []Network{{SSID: "Mine", AccessPoints: []AccessPoint{
			{BSSID: "a", Signal: -82}, {BSSID: "b", Signal: -55},
		}}},
	}
	if r := ws.AnalyzeRoamingQuality(); !r.StickyClient || r.RoamingAdvice != stickyClientAdvice {
		t.Errorf("never roamed: %+v, want sticky", r)
	}
	ws.roamingHistory = []RoamingEvent{{}}
	if r := ws.AnalyzeRoamingQuality(); !r.StickyClient {
		t.Error("one earlier roam must not mask a sticky client")
	}
	ws.clientStats.Signal = -60
	if r := ws.AnalyzeRoamingQuality(); r.StickyClient {
		t.Error("good signal must not be sticky")
	}
}
