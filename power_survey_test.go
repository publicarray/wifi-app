package main

import (
	"strings"
	"testing"
	"time"
)

func surveyAP(device, bssid, band string, channel, signal int) AccessPoint {
	return AccessPoint{SSID: "Mine", BSSID: bssid, Band: band, Channel: channel,
		Signal: signal, TxPower: 22, UniFiDeviceID: device, LastSeen: time.Now()}
}

// walk records n scans, sliding from one signal level to the other.
func walk(s *powerSurvey, n, from, to int, scan func(signal int) []AccessPoint) {
	for i := range n {
		s.record(scan(from+(to-from)*i/(n-1)), time.Now())
	}
}

func onlyRadio(t *testing.T, s *powerSurvey, bssid string) PowerRadioReport {
	t.Helper()
	for _, r := range s.status().Radios {
		if r.BSSID == bssid {
			return r
		}
	}
	t.Fatalf("no report for %s", bssid)
	return PowerRadioReport{}
}

func TestPowerSurveyVerdicts(t *testing.T) {
	single := func(signal int) []AccessPoint {
		return []AccessPoint{surveyAP("", "a", "5GHz", 36, signal)}
	}
	cases := []struct {
		name        string
		n, from, to int
		scan        func(int) []AccessPoint
		verdict     string
		reduce      int
	}{
		{"few samples", 10, -40, -60, single, powerCollecting, 0},
		{"stood still", 40, -40, -42, single, powerCollecting, 0},
		{"weak edge", 40, -40, -75, single, powerWeak, 0},
		{"weak everywhere, standing still", 40, -72, -74, single, powerWeak, 0},
		{"just enough", 40, -40, -65, single, powerKeep, 0},
		{"spare power, no harm", 40, -30, -50, single, powerOptional, 6},
		{"small step", 40, -40, -60, single, powerOptional, 5},
		{"co-channel neighbour AP", 40, -30, -50, func(sig int) []AccessPoint {
			return []AccessPoint{surveyAP("", "a", "5GHz", 36, sig), surveyAP("", "b", "5GHz", 36, -75)}
		}, powerLower, 6},
		{"overlap without spare power", 40, -40, -65, func(sig int) []AccessPoint {
			return []AccessPoint{surveyAP("", "a", "5GHz", 36, sig), surveyAP("", "b", "5GHz", 36, -75)}
		}, powerMove, 0},
		{"overlap and weak spots", 40, -40, -74, func(sig int) []AccessPoint {
			return []AccessPoint{surveyAP("", "a", "5GHz", 36, sig), surveyAP("", "b", "5GHz", 36, -78)}
		}, powerWeak, 0},
		{"other AP on another channel, weak", 40, -30, -50, func(sig int) []AccessPoint {
			return []AccessPoint{surveyAP("", "a", "5GHz", 36, sig), surveyAP("", "b", "5GHz", 44, -75)}
		}, powerOptional, 6},
		// Devices hold a healthy 5 GHz link however loud 2.4 GHz is.
		{"2.4 GHz louder than 5 GHz is no reason", 40, -30, -50, func(sig int) []AccessPoint {
			return []AccessPoint{surveyAP("d", "a", "2.4GHz", 1, sig), surveyAP("d", "b", "5GHz", 36, sig-8)}
		}, powerOptional, 6},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newPowerSurvey("Mine", time.Now())
			walk(s, c.n, c.from, c.to, c.scan)
			r := onlyRadio(t, s, "a")
			if r.Verdict != c.verdict || r.ReduceDb != c.reduce {
				t.Errorf("got %s/%d dB (%s; %+v), want %s/%d", r.Verdict, r.ReduceDb, r.Summary, r, c.verdict, c.reduce)
			}
		})
	}
}

func TestPowerSurveyClinging(t *testing.T) {
	// Walk from AP a to AP b. a is still at -58 right next to b, so phones
	// that arrive on a stay on it. b fades out near a and holds nobody.
	s := newPowerSurvey("Mine", time.Now())
	for i := range 60 {
		b := -80 // behind walls until we reach its room
		if i >= 40 {
			b = -40
		}
		s.record([]AccessPoint{
			surveyAP("", "a", "5GHz", 36, -30-i*28/59),
			surveyAP("", "b", "5GHz", 149, b),
		}, time.Now())
	}
	if r := onlyRadio(t, s, "a"); r.Verdict != powerLower || len(r.Reasons) != 1 {
		t.Errorf("a: got %s %q (%+v), want %s with one reason", r.Verdict, r.Reasons, r, powerLower)
	}
	if r := onlyRadio(t, s, "a"); !strings.Contains(r.Summary, "Lower the 5 GHz power by") {
		t.Errorf("advice must name the band: %q", r.Summary)
	}
	if r := onlyRadio(t, s, "b"); len(r.Reasons) != 0 {
		t.Errorf("b: unexpected reasons %q", r.Reasons)
	}

	// No own coverage area measured means no advice, however much it lingers.
	s = newPowerSurvey("Mine", time.Now())
	walk(s, 40, -30, -50, func(sig int) []AccessPoint {
		second := surveyAP("d2", "b", "5GHz", 149, sig-10)
		return []AccessPoint{surveyAP("d", "a", "5GHz", 36, sig), second}
	})
	if r := onlyRadio(t, s, "b"); r.Verdict != powerCollecting {
		t.Errorf("never the best AP: got %s, want %s", r.Verdict, powerCollecting)
	}
}

func TestPowerSurveyBriefFarRoom(t *testing.T) {
	// A far room counts even when most of the walk was spent near the AP.
	s := newPowerSurvey("Mine", time.Now())
	scan := func(sig int) []AccessPoint { return []AccessPoint{surveyAP("", "a", "5GHz", 36, sig)} }
	walk(s, 500, -30, -50, scan)
	walk(s, 3, -66, -66, scan)
	if r := onlyRadio(t, s, "a"); r.Verdict != powerKeep {
		t.Errorf("got %s (%s), want %s", r.Verdict, r.Summary, powerKeep)
	}
}

func TestPowerSurveyGaps(t *testing.T) {
	s := newPowerSurvey("Mine", time.Now())
	scan := func(sig int) []AccessPoint { return []AccessPoint{surveyAP("", "a", "5GHz", 36, sig)} }
	other := AccessPoint{SSID: "Neighbour", BSSID: "n", Band: "5GHz", Channel: 36, Signal: -80, LastSeen: time.Now()}
	walk(s, 40, -30, -50, scan)

	s.record([]AccessPoint{other}, time.Now())
	if r := onlyRadio(t, s, "a"); r.Verdict != powerOptional {
		t.Errorf("one missed scan: verdict %s, want %s", r.Verdict, powerOptional)
	}
	// An AP the OS still lists but has not heard for a while counts as missing.
	stale := surveyAP("", "a", "5GHz", 36, -50)
	stale.LastSeen = time.Now().Add(-20 * time.Second)
	s.record([]AccessPoint{other, stale}, time.Now())
	if r := onlyRadio(t, s, "a"); r.Verdict != powerGaps || r.ReduceDb != 0 {
		t.Errorf("dropout: verdict %s/%d, want %s/0", r.Verdict, r.ReduceDb, powerGaps)
	}
}

func TestPowerSurveyBounces(t *testing.T) {
	now := time.Now()
	s := newPowerSurvey("Mine", now)
	walk(s, 40, -30, -50, func(sig int) []AccessPoint {
		return []AccessPoint{surveyAP("", "a", "5GHz", 36, sig), surveyAP("", "b", "5GHz", 149, -75),
			surveyAP("", "c", "2.4GHz", 1, sig)}
	})
	roam := func(from, to string, at time.Duration) {
		s.recordRoam(RoamingEvent{PreviousBSSID: from, NewBSSID: to, Timestamp: now.Add(at)})
	}
	// Walking back after minutes, and falling back to 2.4 GHz, are both normal.
	roam("a", "b", 0)
	roam("b", "a", 5*time.Minute)
	roam("a", "c", 10*time.Minute)
	roam("c", "a", 10*time.Minute+5*time.Second)
	roam("a", "c", 11*time.Minute)
	roam("c", "a", 11*time.Minute+5*time.Second)
	if r := onlyRadio(t, s, "a"); r.Verdict != powerOptional {
		t.Errorf("normal roams: got %s %q, want %s", r.Verdict, r.Reasons, powerOptional)
	}
	for i := range 2 {
		at := 20*time.Minute + time.Duration(i)*time.Minute
		roam("A", "B", at)
		roam("B", "A", at+8*time.Second)
	}
	if r := onlyRadio(t, s, "a"); r.Verdict != powerLower || len(r.Reasons) != 1 {
		t.Errorf("bouncing: got %s %q, want %s", r.Verdict, r.Reasons, powerLower)
	}
}

func TestPowerSurveyFallbackAndLoad(t *testing.T) {
	for _, c := range []struct {
		low  int
		want string
	}{{-60, "did cover"}, {-80, "did not cover"}} {
		s := newPowerSurvey("Mine", time.Now())
		walk(s, 40, -40, -75, func(sig int) []AccessPoint {
			five := surveyAP("d", "a", "5GHz", 36, sig)
			five.BSSLoadUtilization = intPtr(40)
			neighbour := surveyAP("", "n", "5GHz", 36, -85)
			neighbour.SSID = "Neighbour"
			return []AccessPoint{five, surveyAP("d", "b", "2.4GHz", 1, c.low), neighbour}
		})
		r := onlyRadio(t, s, "a")
		if r.Verdict != powerWeak || !strings.Contains(r.Summary, c.want) {
			t.Errorf("2.4 GHz at %d: got %s %q, want %q", c.low, r.Verdict, r.Summary, c.want)
		}
		if r.BusyPct == nil || *r.BusyPct != 40 || r.Broadcasts != 2 {
			t.Errorf("busy %v, broadcasts %d; want 40, 2", r.BusyPct, r.Broadcasts)
		}
	}
}

func TestPowerSurveyOtherSSIDIsNoCoverage(t *testing.T) {
	s := newPowerSurvey("Mine", time.Now())
	iot := surveyAP("garage", "iot", "5GHz", 44, -40)
	iot.SSID = "IoT"
	walk(s, 40, -30, -50, func(sig int) []AccessPoint {
		return []AccessPoint{surveyAP("d", "a", "5GHz", 36, sig), iot}
	})
	for range 3 {
		s.record([]AccessPoint{iot}, time.Now())
	}
	if r := onlyRadio(t, s, "a"); r.Verdict != powerGaps {
		t.Errorf("got %s, want %s: an IoT-only AP does not cover this network", r.Verdict, powerGaps)
	}
	if n := len(s.status().Radios); n != 1 {
		t.Errorf("got %d radios, want only the one with this network", n)
	}
}

func TestPowerSurveyControllerMatchComesAndGoes(t *testing.T) {
	s := newPowerSurvey("Mine", time.Now())
	for i := range 60 {
		device := "d" // matched only during the middle of the walk
		if i < 20 || i >= 40 {
			device = ""
		}
		a := surveyAP(device, "a", "5GHz", 36, -30-i/3)
		if device != "" {
			a.UniFiName = "Studio"
		}
		s.record([]AccessPoint{a}, time.Now())
	}
	got := s.status().Radios
	if len(got) != 1 || got[0].Samples != 60 || got[0].Name != "Studio" || got[0].Strongest != -30 {
		t.Errorf("want one radio with all 60 samples, got %+v", got)
	}
}

func TestStopScanningEndsPowerSurvey(t *testing.T) {
	ws := &WiFiService{scanning: true, powerSurvey: newPowerSurvey("Mine", time.Now())}
	ws.StopScanning()
	if ws.GetPowerSurvey().Running {
		t.Error("the walk still claims to be running without scans")
	}
}

func TestPowerSurveyOwnership(t *testing.T) {
	s := newPowerSurvey("Mine", time.Now())
	guest := surveyAP("d", "guest", "5GHz", 36, -50)
	guest.SSID = "Guest"
	neighbour := surveyAP("", "n", "5GHz", 36, -40)
	neighbour.SSID = "Neighbour"
	s.record([]AccessPoint{guest, surveyAP("d", "a", "5GHz", 36, -54), neighbour}, time.Now())

	got := s.status().Radios
	if len(got) != 1 || got[0].BSSID != "a" || got[0].Strongest != -52 {
		t.Errorf("want the two SSIDs of one radio merged at -52 and the neighbour ignored, got %+v", got)
	}

	s.running = false
	s.record([]AccessPoint{guest}, time.Now())
	if s.scans != 1 {
		t.Errorf("a stopped walk kept recording")
	}
}

func TestPowerSurveyGapChargesBothSides(t *testing.T) {
	s := newPowerSurvey("Mine", time.Now())
	walk(s, 40, -30, -50, func(sig int) []AccessPoint { return []AccessPoint{surveyAP("", "a", "5GHz", 36, sig)} })
	for range 3 {
		s.record(nil, time.Now())
	}
	walk(s, 40, -55, -35, func(sig int) []AccessPoint { return []AccessPoint{surveyAP("", "b", "5GHz", 149, sig)} })
	for _, bssid := range []string{"a", "b"} {
		if r := onlyRadio(t, s, bssid); r.Verdict != powerGaps || r.MissedScans != 2 {
			t.Errorf("%s: got %s with %d missed, want %s with 2", bssid, r.Verdict, r.MissedScans, powerGaps)
		}
	}
}

func TestPowerSurveyDeviceReadopted(t *testing.T) {
	s := newPowerSurvey("Mine", time.Now())
	for i, device := range []string{"d1", "d1", "d2", "d2"} {
		s.record([]AccessPoint{surveyAP(device, "a", "5GHz", 36, -40-i)}, time.Now())
	}
	if got := s.status().Radios; len(got) != 1 || got[0].Samples != 4 {
		t.Errorf("want one radio with 4 samples, got %+v", got)
	}
}

func TestPowerSurveyStoppedEarly(t *testing.T) {
	s := newPowerSurvey("Mine", time.Now())
	s.record([]AccessPoint{surveyAP("", "a", "5GHz", 36, -36)}, time.Now())
	s.running = false
	if r := onlyRadio(t, s, "a"); !strings.HasPrefix(r.Summary, "Stopped with 1 of 20") {
		t.Errorf("a finished walk says %q", r.Summary)
	}
}
