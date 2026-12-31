package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMatchUniFiDevice(t *testing.T) {
	devices := []UniFiDeviceInfo{
		{Name: "Office", MAC: "68:d7:9a:11:22:30"},
		{Name: "Garage", MAC: "68:d7:9a:11:22:60"},
		{Name: "Attic", MAC: "f0:9f:c2:aa:bb:cc"},
	}

	cases := []struct {
		name    string
		bssid   string
		want    string
		matched bool
	}{
		{"exact match", "68:d7:9a:11:22:30", "Office", true},
		{"first octet flipped (virtual BSSID)", "6a:d7:9a:11:22:30", "Office", true},
		{"last octet offset within range", "6a:d7:9a:11:22:33", "Office", true},
		{"nearest device wins", "68:d7:9a:11:22:5e", "Garage", true},
		{"offset too large", "68:d7:9a:11:22:45", "", false},
		{"different middle octets", "68:d7:9a:ff:22:30", "", false},
		{"unrelated vendor", "aa:bb:cc:dd:ee:ff", "", false},
		{"virtual bssid, flipped first octet and +1 last", "6a:d7:9a:11:22:31", "Office", true},
		{"invalid bssid", "not-a-mac", "", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := matchUniFiDevice(devices, c.bssid)
			if ok != c.matched {
				t.Fatalf("matched=%v, want %v (got %+v)", ok, c.matched, got)
			}
			if ok && got.Name != c.want {
				t.Errorf("matched %q, want %q", got.Name, c.want)
			}
		})
	}
}

func TestMatchUniFiDevice_FourthOctetStride(t *testing.T) {
	// Real-world U6+ example: device base MAC 1c:6a:1b:94:08:e9 broadcasts
	// virtual BSSIDs with a flipped first octet and the 4th octet stepped in
	// 0x10 strides per SSID (94 → a4 → b4).
	devices := []UniFiDeviceInfo{
		{Name: "Studio", MAC: "1c:6a:1b:94:08:e9"},
	}

	for _, bssid := range []string{
		"1e:6a:1b:94:08:e9", // first-octet variant of the base MAC
		"1e:6a:1b:a4:08:e9", // +0x10 stride, second SSID
		"1e:6a:1b:b4:08:e9", // +0x20 stride, third SSID
	} {
		got, ok := matchUniFiDevice(devices, bssid)
		if !ok || got.Name != "Studio" {
			t.Errorf("bssid %s: matched=%v got=%q, want Studio", bssid, ok, got.Name)
		}
	}

	// Low nibble differs — not a 0x10 stride, must not match.
	if got, ok := matchUniFiDevice(devices, "1e:6a:1b:a5:08:e9"); ok {
		t.Errorf("non-stride 4th octet matched %+v", got)
	}
	// Stride beyond 7 SSIDs out (delta 0x80) — must not match.
	if got, ok := matchUniFiDevice(devices, "1e:6a:1b:14:08:e9"); ok {
		t.Errorf("out-of-range stride matched %+v", got)
	}
}

func TestMatchUniFiDevice_StrideWithRadioOffset(t *testing.T) {
	// Real-world U6+ example: each radio has its own last octet (base+1 here)
	// and each SSID steps the 4th octet, so both schemes apply at once.
	devices := []UniFiDeviceInfo{{Name: "Studio", MAC: "58:d6:1f:af:14:29"}}
	for _, bssid := range []string{
		"58:d6:1f:af:14:2a",
		"5a:d6:1f:9f:14:2a",
		"5a:d6:1f:bf:14:2a",
		"5a:d6:1f:cf:14:2a",
		"5a:d6:1f:1f:14:2a",
	} {
		if got, ok := matchUniFiDevice(devices, bssid); !ok || got.Name != "Studio" {
			t.Errorf("bssid %s: got %q ok=%v, want Studio", bssid, got.Name, ok)
		}
	}
	if got, ok := matchUniFiDevice(devices, "5a:d6:1f:bf:14:2d"); ok {
		t.Errorf("last octet too far from the base matched %+v", got)
	}

	if got, ok := matchUniFiDevice(devices, "5a:d6:1f:bf:14:28"); ok {
		t.Errorf("an address below the base MAC matched %+v", got)
	}
	// Two units fit: base+3 of one, base+1 of the other.
	near := append(devices[:1:1], UniFiDeviceInfo{Name: "Near", MAC: "58:d6:1f:af:14:2b"})
	if got, ok := matchUniFiDevice(near, "5a:d6:1f:bf:14:2c"); ok {
		t.Errorf("ambiguous offset matched %+v", got)
	}

	// Two units one apart: the exact last octet wins at any stride.
	devices = append(devices, UniFiDeviceInfo{Name: "Next", MAC: "58:d6:1f:af:14:2a"})
	if got, ok := matchUniFiDevice(devices, "5a:d6:1f:1f:14:2a"); !ok || got.Name != "Next" {
		t.Errorf("got %q ok=%v, want Next", got.Name, ok)
	}
}

func TestMatchUniFiDevice_LastOctetPreferredOverStride(t *testing.T) {
	// A BSSID one-off the last octet of device A is a closer derivation than
	// a 0x10 4th-octet stride from device B — A must win, not tie.
	devices := []UniFiDeviceInfo{
		{Name: "A", MAC: "1c:6a:1b:94:08:e8"},
		{Name: "B", MAC: "1c:6a:1b:84:08:e9"},
	}
	got, ok := matchUniFiDevice(devices, "1e:6a:1b:94:08:e9")
	if !ok || got.Name != "A" {
		t.Fatalf("got %q ok=%v, want A", got.Name, ok)
	}
}

func TestMatchUniFiDevice_AmbiguousTieSkipped(t *testing.T) {
	// Two sequential units whose last octets are equidistant from the BSSID —
	// must be treated as ambiguous, not guessed.
	devices := []UniFiDeviceInfo{
		{Name: "A", MAC: "68:d7:9a:11:22:10"},
		{Name: "B", MAC: "68:d7:9a:11:22:14"},
	}
	if got, ok := matchUniFiDevice(devices, "68:d7:9a:11:22:12"); ok {
		t.Fatalf("expected ambiguous tie to be skipped, matched %+v", got)
	}
}

func boolPtr(b bool) *bool { return &b }

func TestPickHiddenWLANs(t *testing.T) {
	cases := []struct {
		name  string
		wlans []uniFiWLAN
		want  string
	}{
		{
			name: "single hidden wlan",
			wlans: []uniFiWLAN{
				{Name: "Main", Hidden: boolPtr(false)},
				{Name: "IoT", Hidden: boolPtr(true)},
			},
			want: "IoT",
		},
		{
			name: "hideSsid variant field",
			wlans: []uniFiWLAN{
				{Name: "Main"},
				{Name: "Cameras", HideSSID: boolPtr(true)},
			},
			want: "Cameras",
		},
		{
			name: "ssid field preferred over name",
			wlans: []uniFiWLAN{
				{Name: "wlan-cfg-1", SSID: "Backhaul", Hidden: boolPtr(true)},
			},
			want: "Backhaul",
		},
		{
			name: "disabled hidden wlan ignored",
			wlans: []uniFiWLAN{
				{Name: "Old", Hidden: boolPtr(true), Enabled: boolPtr(false)},
				{Name: "IoT", Hidden: boolPtr(true)},
			},
			want: "IoT",
		},
		{
			name: "two hidden wlans is ambiguous",
			wlans: []uniFiWLAN{
				{Name: "IoT", Hidden: boolPtr(true)},
				{Name: "Cameras", Hidden: boolPtr(true)},
			},
			want: "",
		},
		{
			name:  "no hidden wlans",
			wlans: []uniFiWLAN{{Name: "Main"}},
			want:  "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ""
			if hidden := pickHiddenWLANs(c.wlans); len(hidden) > 0 {
				got = hidden[0].displayName()
			}
			if got != c.want {
				t.Errorf("picked %q, want %q", got, c.want)
			}
		})
	}
}

func TestUniFiPollerResolveAPNames(t *testing.T) {
	p := NewUniFiPoller(newLiveConfig(DefaultConfig()))
	p.devices = []UniFiDeviceInfo{
		{Name: "Studio", MAC: "1c:6a:1b:94:08:e9"},
	}

	got := p.ResolveAPNames([]string{
		"1e:6a:1b:b4:08:e9", // stride variant → Studio
		"aa:bb:cc:dd:ee:ff", // unmatched → omitted
		"",                  // empty → omitted
	})
	if len(got) != 1 || got["1e:6a:1b:b4:08:e9"] != "Studio" {
		t.Errorf("ResolveAPNames = %v, want map[1e:6a:1b:b4:08:e9:Studio]", got)
	}
}

func TestPickUniFiSite(t *testing.T) {
	sites := []uniFiSite{
		{ID: "abc", Name: "Default"},
		{ID: "def", Name: "Warehouse"},
	}
	if s, ok := pickUniFiSite(sites, ""); !ok || s.ID != "abc" {
		t.Errorf("empty preference should pick first site, got %+v ok=%v", s, ok)
	}
	if s, ok := pickUniFiSite(sites, "warehouse"); !ok || s.ID != "def" {
		t.Errorf("name match failed, got %+v ok=%v", s, ok)
	}
	if s, ok := pickUniFiSite(sites, "def"); !ok || s.ID != "def" {
		t.Errorf("id match failed, got %+v ok=%v", s, ok)
	}
	if _, ok := pickUniFiSite(sites, "nope"); ok {
		t.Errorf("unknown preference should not match")
	}
	if _, ok := pickUniFiSite(nil, ""); ok {
		t.Errorf("no sites should not match")
	}
}

func TestMatchUniFiDevice_StrideWraps(t *testing.T) {
	devices := []UniFiDeviceInfo{{Name: "Studio", MAC: "1c:6a:1b:f4:08:e9"}}
	if got, ok := matchUniFiDevice(devices, "1e:6a:1b:04:08:e9"); !ok || got.Name != "Studio" {
		t.Errorf("wrapped stride: got %q ok=%v, want Studio", got.Name, ok)
	}
}

func TestUplinkPortSpeed(t *testing.T) {
	one := []uniFiPort{{State: "UP", SpeedMbps: 1000}, {State: "DOWN"}}
	if got := uplinkPortSpeed(one); got != 1000 {
		t.Errorf("single up port = %d, want 1000", got)
	}
	two := []uniFiPort{{State: "UP", SpeedMbps: 1000}, {State: "UP", SpeedMbps: 10000}}
	if got := uplinkPortSpeed(two); got != 0 {
		t.Errorf("ambiguous ports = %d, want 0", got)
	}
}

func TestEnrichAccessPoints_HiddenLabel(t *testing.T) {
	var iot uniFiWLAN
	if err := json.Unmarshal([]byte(`{"name":"IoT","hideName":true,"broadcastingFrequenciesGHz":[2.4],
		"broadcastingDeviceFilter":{"type":"DEVICES","deviceIds":["a"]},
		"securityConfiguration":{"type":"WPA2_PERSONAL"}}`), &iot); err != nil {
		t.Fatal(err)
	}
	p := NewUniFiPoller(newLiveConfig(DefaultConfig()))
	p.hiddenWLANs = []uniFiWLAN{iot}
	p.devices = []UniFiDeviceInfo{
		{ID: "a", MAC: "68:d7:9a:11:22:30"},
		{ID: "b", MAC: "68:d7:9a:55:22:30"},
	}
	ap := func(bssid, band, sec string) AccessPoint {
		return AccessPoint{BSSID: bssid, Band: band, Security: sec}
	}
	cases := []struct {
		name string
		aps  []AccessPoint
		want string // label expected on aps[0]
	}{
		{"fits", []AccessPoint{ap("68:d7:9a:11:22:31", "2.4GHz", "WPA2")}, "IoT"},
		{"wrong band", []AccessPoint{ap("68:d7:9a:11:22:31", "5GHz", "WPA2")}, ""},
		{"wrong security", []AccessPoint{ap("68:d7:9a:11:22:31", "2.4GHz", "Open")}, ""},
		{"unassigned AP", []AccessPoint{ap("68:d7:9a:55:22:31", "2.4GHz", "WPA2")}, ""},
		{"two candidates", []AccessPoint{
			ap("68:d7:9a:11:22:31", "2.4GHz", "WPA2"),
			ap("68:d7:9a:11:22:32", "2.4GHz", "WPA2"),
		}, ""},
	}
	for _, c := range cases {
		p.EnrichAccessPoints(c.aps)
		if got := c.aps[0].UniFiHiddenSSID; got != c.want {
			t.Errorf("%s: label %q, want %q", c.name, got, c.want)
		}
	}
}

// pollerFixture serves one AP whose client list fails and whose statistics
// request blocks until release is closed.
func pollerFixture(t *testing.T, release chan struct{}) *UniFiPoller {
	t.Helper()
	const base = "/proxy/network/integration/v1"
	mux := http.NewServeMux()
	reply := func(path, body string) {
		mux.HandleFunc(base+path, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) })
	}
	reply("/info", `{"applicationVersion":"11.1.69"}`)
	reply("/sites", `{"totalCount":1,"data":[{"id":"s","name":"Default"}]}`)
	reply("/sites/s/devices", `{"totalCount":1,"data":[{"id":"a","name":"AP","macAddress":"68:d7:9a:11:22:30"}]}`)
	reply("/sites/s/devices/a", `{"interfaces":{"radios":[{"frequencyGHz":2.4},{"frequencyGHz":5}]}}`)
	mux.HandleFunc(base+"/sites/s/clients", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	mux.HandleFunc(base+"/sites/s/devices/a/statistics/latest", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, `{"cpuUtilizationPct":0,"interfaces":{"radios":[{"frequencyGHz":2.4,"txRetriesPct":0},{"frequencyGHz":5}]}}`)
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)

	cfg := DefaultConfig()
	cfg.UniFiControllerURL = srv.URL
	cfg.UniFiAPIKey = testAPIKey
	cfg.UniFiAllowInsecureTLS = true
	return NewUniFiPoller(newLiveConfig(cfg))
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestUniFiPollerTick(t *testing.T) {
	release := make(chan struct{})
	p := pollerFixture(t, release)
	done := make(chan struct{})
	go func() { p.tick(context.Background()); close(done) }()

	// Basics are visible while the statistics request is still blocked.
	waitFor(t, "basic snapshot", func() bool { return p.Snapshot().Connected })
	s := p.Snapshot()
	if len(s.Devices) != 1 || s.Devices[0].Name != "AP" {
		t.Fatalf("basic snapshot devices = %+v", s.Devices)
	}
	if s.WirelessClients != nil || s.WiredClients != nil || s.Devices[0].ClientCount != nil {
		t.Errorf("client counts must be unknown when the client list fails: %+v", s)
	}
	if !strings.Contains(s.Error, "client list unavailable") {
		t.Errorf("Error = %q", s.Error)
	}

	close(release)
	<-done
	s = p.Snapshot()
	d := s.Devices[0]
	if s.ApplicationVersion != "11.1.69" {
		t.Errorf("ApplicationVersion = %q", s.ApplicationVersion)
	}
	if d.CPUPct == nil || *d.CPUPct != 0 {
		t.Errorf("CPUPct = %v, want a real 0", d.CPUPct)
	}
	if d.MemPct != nil {
		t.Errorf("MemPct = %v, want nil when absent", *d.MemPct)
	}
	if len(d.Radios) != 2 || d.Radios[0].TxRetriesPct == nil || d.Radios[1].TxRetriesPct != nil {
		t.Errorf("radios = %+v, want retry 0 on 2.4 and unknown on 5", d.Radios)
	}
}

func TestUniFiPollerPokeAbandonsRound(t *testing.T) {
	p := pollerFixture(t, make(chan struct{})) // statistics never answer
	done := make(chan struct{})
	go func() { p.tick(context.Background()); close(done) }()
	waitFor(t, "basic snapshot", func() bool { return p.Snapshot().Connected })

	p.Poke()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("tick kept running after Poke")
	}
}

func TestUniFiPollerWaitingStatus(t *testing.T) {
	entered, release := make(chan struct{}, 8), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	cfg := DefaultConfig()
	cfg.UniFiControllerURL = srv.URL
	cfg.UniFiAPIKey = testAPIKey
	p := NewUniFiPoller(newLiveConfig(cfg))
	done := make(chan struct{})
	go func() { p.tick(context.Background()); close(done) }()

	<-entered
	if s := p.Snapshot(); !s.Configured || s.Connected || s.Error != "" {
		t.Errorf("status during first poll = %+v, want configured and waiting", s)
	}
	close(release)
	<-done
	if s := p.Snapshot(); s.Error == "" {
		t.Error("expected an error after the failed poll")
	}
}
