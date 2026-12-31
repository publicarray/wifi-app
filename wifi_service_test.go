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

func TestClientStatsFollowRoam(t *testing.T) {
	ws := &WiFiService{config: newLiveConfig(DefaultConfig())}
	update := func(bssid, freq, rate string, station map[string]string) {
		station["tx_bitrate_info"] = rate
		station["tx_packets"] = "200"
		ws.updateClientStatsLocked("wlan0", map[string]string{
			"connected": "true", "ssid": "Mine", "bssid": bssid, "frequency": freq, "signal": "-50",
		}, nil, station, nil, "", "")
	}
	update("a", "5180", "HE-MCS 9 80MHz HE-NSS 2", map[string]string{"tx_retries": "10"})
	if ws.clientStats.RetryRate == nil || *ws.clientStats.RetryRate != 5 {
		t.Errorf("retry rate = %v, want 5", ws.clientStats.RetryRate)
	}
	update("b", "2412", "HT-MCS 7 20MHz", map[string]string{})
	s := ws.clientStats
	if s.ChannelWidth != 20 || s.Channel != 1 || s.WiFiStandard != "WiFi 4 (802.11n)" || s.MIMOConfig != "1x1" {
		t.Errorf("stats still describe the previous AP: %+v", s)
	}
	if s.TxRetries != nil || s.RetryRate != nil {
		t.Errorf("unreported retries must stay unknown, got %v / %v", s.TxRetries, s.RetryRate)
	}
}

func TestClientStatsImproveOnFirstRate(t *testing.T) {
	ws := &WiFiService{config: newLiveConfig(DefaultConfig())}
	for _, rate := range []string{"", "20MHz", "80MHz HE-MCS 11 HE-NSS 2", "20MHz"} {
		ws.updateClientStatsLocked("wlan0", map[string]string{"connected": "true", "bssid": "a", "signal": "-50"},
			nil, map[string]string{"tx_bitrate_info": rate}, nil, "", "")
	}
	if s := ws.clientStats; s.WiFiStandard != "WiFi 6 (802.11ax)" || s.ChannelWidth != 80 || s.MIMOConfig != "2x2" {
		t.Errorf("got %q, %d MHz, %q", s.WiFiStandard, s.ChannelWidth, s.MIMOConfig)
	}
}
