package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// The AP power check answers "is this AP louder than it needs to be?" from
// measurements only. The user walks the area that needs coverage while scans
// record how strongly each of their own radios is heard. The weakest signal a
// radio delivers in the places where it is the best choice shows how much
// power is spare. One reading at a desk can't show that.
const (
	powerTargetDbm    = -67 // usual design target for voice/video coverage
	powerSafetyDb     = 3   // kept in reserve; phones hear worse than laptops
	powerMaxStepDb    = 6   // never suggest more in one go: change, then re-walk
	powerMinSamples   = 20
	powerMinSpreadDb  = 10 // less variation than this means nobody walked anywhere
	powerCoChannelDbm = -82
	powerSeenSlack    = time.Second // clock rounding between a scan start and "last seen"
	powerMissesForGap = 2           // a single missed scan is normal
	powerMaxSamples   = 5000        // per radio, > 5 h at the default interval
	powerSharedPct    = 20          // share of samples that makes an overlap worth reporting

	// Published client behaviour (Apple, "Wi-Fi roaming support"): iPhone and
	// iPad keep their AP until it drops below -70 dBm, and move only to one at
	// least 8 dB stronger. Macs hold on longer (-75 dBm, 12 dB).
	powerRoamTriggerDbm = -70
	powerRoamBetterDb   = 8

	powerBounceWindow = 30 * time.Second // A->B->A faster than this is not someone walking back
	powerMinBounces   = 2
)

// Verdicts reported per radio.
const (
	powerCollecting = "collecting" // not enough evidence yet
	powerGaps       = "gaps"       // coverage dropped out: don't lower
	powerWeak       = "weak"       // too quiet for the area
	powerKeep       = "keep"       // no spare power
	powerMove       = "move"       // overlaps another own AP, but has no spare power
	powerOptional   = "optional"   // spare power, but no sign that it hurts
	powerLower      = "lower"      // spare power and a measured reason to lower it
)

type powerRadio struct {
	report  PowerRadioReport
	device  string // controller device id, once matched
	signals []int  // samples where this radio was the best one in its band
	missed  int
	busySum int // channel utilisation reported by the AP itself
	busyN   int

	// 5/6 GHz scans below target, and how many of those 2.4 GHz covered.
	weak, weakCovered int
	heard             int // scans that heard this radio at all

	sameChannel int // samples with another own AP audible on the same channel
	bounces     int // times this device switched away and straight back, or the reverse
	clinging    int // scans where a device would stay here although another own AP is far better
}

// powerSurvey accumulates one walk. All access is under WiFiService.mu.
type powerSurvey struct {
	ssid      string
	startedAt time.Time
	running   bool
	scans     int
	radios    map[string]*powerRadio
	lastBest  map[string]string // band -> radio key
	misses    map[string]int    // band -> consecutive scans without an own radio
	keys      map[string]string // BSSID -> radio key
	carries   map[string]bool   // radio keys known to broadcast the surveyed SSID
	lastRoam  *RoamingEvent
}

func newPowerSurvey(ssid string, now time.Time) *powerSurvey {
	return &powerSurvey{
		ssid: ssid, startedAt: now, running: true,
		radios:   map[string]*powerRadio{},
		lastBest: map[string]string{},
		misses:   map[string]int{},
		keys:     map[string]string{},
		carries:  map[string]bool{},
	}
}

type heardRadio struct {
	key, device, band string
	channel, signal   int
}

// radioKey names the radio behind a BSSID. One radio broadcasts a BSSID per
// SSID; those the controller matches to the same device and band are merged.
// The answer is remembered, because the match comes and goes with the
// controller connection while the radio stays the same.
func (s *powerSurvey) radioKey(ap AccessPoint) string {
	bssid := strings.ToLower(ap.BSSID)
	old, known := s.keys[bssid]
	if ap.UniFiDeviceID == "" {
		if known {
			return old
		}
		s.keys[bssid] = bssid
		return bssid
	}
	key := ap.UniFiDeviceID + "/" + ap.Band
	if known && old != key {
		s.mergeRadio(old, key)
	}
	s.keys[bssid] = key
	return key
}

// mergeRadio moves what was recorded under one key to another.
func (s *powerSurvey) mergeRadio(from, to string) {
	src := s.radios[from]
	delete(s.radios, from)
	if s.carries[from] {
		s.carries[to] = true
	}
	for band, key := range s.lastBest {
		if key == from {
			s.lastBest[band] = to
		}
	}
	dst := s.radios[to]
	if src == nil {
		return
	}
	if dst == nil {
		s.radios[to] = src
		return
	}
	dst.signals = append(dst.signals, src.signals...)
	dst.missed += src.missed
	dst.heard += src.heard
	dst.busySum += src.busySum
	dst.busyN += src.busyN
	dst.weak += src.weak
	dst.weakCovered += src.weakCovered
	dst.sameChannel += src.sameChannel
	dst.bounces += src.bounces
	dst.clinging += src.clinging
	dst.report.Broadcasts = max(dst.report.Broadcasts, src.report.Broadcasts)
}

// record adds one completed scan. APs not heard since scanStart are leftovers
// the OS still lists.
func (s *powerSurvey) record(aps []AccessPoint, scanStart time.Time) {
	if !s.running {
		return
	}

	groups := map[string][]AccessPoint{}
	broadcasts := map[string]int{} // band/channel -> audible BSSIDs, neighbours included
	for _, ap := range aps {
		if ap.Signal >= 0 || ap.LastSeen.Before(scanStart.Add(-powerSeenSlack)) {
			continue
		}
		broadcasts[fmt.Sprintf("%s/%d", ap.Band, ap.Channel)]++
		_, known := s.keys[strings.ToLower(ap.BSSID)]
		if !known && ap.UniFiDeviceID == "" && ap.SSID != s.ssid {
			continue // someone else's
		}
		key := s.radioKey(ap)
		if ap.SSID == s.ssid || ap.UniFiHiddenSSID == s.ssid {
			s.carries[key] = true
		}
		groups[key] = append(groups[key], ap)
	}
	// An own radio that doesn't offer this network gives it no coverage.
	for key := range groups {
		if !s.carries[key] {
			delete(groups, key)
		}
	}
	s.scans++

	byBand := map[string][]heardRadio{}
	for key, group := range groups {
		sum := 0
		lead := group[0]
		for _, ap := range group {
			sum += ap.Signal
			if ap.SSID == s.ssid && lead.SSID != s.ssid {
				lead = ap
			}
		}
		r := s.radios[key]
		if r == nil {
			r = &powerRadio{}
			s.radios[key] = r
		}
		r.heard++
		r.report.BSSID, r.report.Band, r.report.Channel = lead.BSSID, lead.Band, lead.Channel
		if lead.UniFiDeviceID != "" {
			r.device = lead.UniFiDeviceID
			r.report.Name, r.report.PowerMode = lead.UniFiName, lead.UniFiPowerMode
		}
		r.report.TxPower = lead.TxPower
		r.report.Broadcasts = max(r.report.Broadcasts, broadcasts[fmt.Sprintf("%s/%d", lead.Band, lead.Channel)])
		for _, ap := range group {
			if ap.BSSLoadUtilization != nil {
				r.busySum += *ap.BSSLoadUtilization
				r.busyN++
				break
			}
		}
		byBand[lead.Band] = append(byBand[lead.Band], heardRadio{
			key: key, device: r.device, band: lead.Band, channel: lead.Channel,
			signal: int(math.Round(float64(sum) / float64(len(group)))),
		})
	}

	covered24 := slices.ContainsFunc(byBand["2.4GHz"], func(h heardRadio) bool { return h.signal >= powerTargetDbm })
	noteWeak := func(r *powerRadio) {
		r.weak++
		if covered24 {
			r.weakCovered++
		}
	}

	for band, heard := range byBand {
		gap := s.misses[band]
		s.misses[band] = 0
		best := heard[0]
		for _, h := range heard[1:] {
			if h.signal > best.signal {
				best = h
			}
		}
		// The gap also borders on the radio found at its far side.
		if gap >= powerMissesForGap && s.lastBest[band] != best.key {
			s.radios[best.key].missed += gap - powerMissesForGap + 1
		}
		s.lastBest[band] = best.key
		for _, h := range heard {
			otherAP := h.device == "" || h.device != best.device
			if otherAP && h.signal >= powerRoamTriggerDbm && best.signal-h.signal >= powerRoamBetterDb {
				s.radios[h.key].clinging++
			}
		}
		r := s.radios[best.key]
		if best.signal < powerTargetDbm {
			noteWeak(r)
		}
		if len(r.signals) >= powerMaxSamples {
			continue
		}
		r.signals = append(r.signals, best.signal)
		sameChannel := false
		for _, h := range heard {
			if h.key == best.key {
				continue
			}
			sameChannel = sameChannel || h.channel == best.channel && h.signal >= powerCoChannelDbm
		}
		if sameChannel {
			r.sameChannel++
		}
	}

	for band, key := range s.lastBest {
		if len(byBand[band]) > 0 {
			continue
		}
		s.misses[band]++
		if s.misses[band] >= powerMissesForGap {
			s.radios[key].missed++
			noteWeak(s.radios[key])
		}
	}
}

// recordRoam notes when this device switches between two APs and straight back.
func (s *powerSurvey) recordRoam(ev RoamingEvent) {
	if !s.running {
		return
	}
	prev := s.lastRoam
	s.lastRoam = &ev
	if prev == nil || ev.Timestamp.Sub(prev.Timestamp) > powerBounceWindow ||
		!strings.EqualFold(prev.PreviousBSSID, ev.NewBSSID) || !strings.EqualFold(prev.NewBSSID, ev.PreviousBSSID) {
		return
	}
	a := s.radios[s.keys[strings.ToLower(ev.PreviousBSSID)]]
	b := s.radios[s.keys[strings.ToLower(ev.NewBSSID)]]
	// Changing band is a normal fallback at the edge of 5 GHz, not two APs
	// competing for the device.
	if a == nil || b == nil || a == b || a.report.Band != b.report.Band {
		return
	}
	a.bounces++
	b.bounces++
	s.lastRoam = nil // A->B->A->B is one bounce and a half, not two
}

func (s *powerSurvey) status() PowerSurveyStatus {
	if s == nil {
		return PowerSurveyStatus{TargetDbm: powerTargetDbm, Radios: []PowerRadioReport{}}
	}
	out := PowerSurveyStatus{
		Running: s.running, SSID: s.ssid, StartedAt: s.startedAt, Scans: s.scans,
		TargetDbm: powerTargetDbm, Radios: make([]PowerRadioReport, 0, len(s.radios)),
	}
	for _, r := range s.radios {
		rep := r.evaluate()
		if !s.running && rep.Verdict == powerCollecting && rep.Samples > 0 {
			rep.Summary = fmt.Sprintf("Stopped with %d of %d samples, too few for advice. Walk again for longer.", rep.Samples, powerMinSamples)
			if rep.Samples >= powerMinSamples {
				rep.Summary = "The signal barely changed during this walk, so there is no advice. Walk again, to the furthest places that need WiFi."
			}
		}
		out.Radios = append(out.Radios, rep)
	}
	slices.SortFunc(out.Radios, func(a, b PowerRadioReport) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		if c := strings.Compare(a.Band, b.Band); c != 0 {
			return c
		}
		return strings.Compare(a.BSSID, b.BSSID)
	})
	return out
}

func (r *powerRadio) evaluate() PowerRadioReport {
	rep := r.report
	rep.Samples = len(r.signals)
	rep.MissedScans = r.missed
	rep.Reasons = []string{}
	if r.busyN > 0 {
		rep.BusyPct = intPtr(r.busySum / r.busyN)
	}
	if rep.Samples == 0 {
		rep.Verdict = powerCollecting
		rep.Summary = "Another of your APs has been stronger everywhere so far."
		return rep
	}

	sorted := slices.Clone(r.signals)
	slices.Sort(sorted)
	rep.Strongest = sorted[len(sorted)-1]
	// Second weakest, so one bad reading doesn't decide the outcome. Not a
	// percentile: that would ignore a far room visited only briefly.
	rep.Weakest = sorted[min(1, len(sorted)-1)]

	pct := func(n int) int { return n * 100 / rep.Samples }
	if p := pct(r.sameChannel); p >= powerSharedPct {
		rep.Reasons = append(rep.Reasons, fmt.Sprintf(
			"In %d%% of samples another of your APs was audible on the same channel (%d), so they share its airtime. Try a different channel first.", p, rep.Channel))
	}
	if r.bounces >= powerMinBounces {
		rep.Reasons = append(rep.Reasons, fmt.Sprintf(
			"This device switched between it and another of your APs and straight back %d times.", r.bounces))
	}
	if p := r.clinging * 100 / r.heard; p >= powerSharedPct {
		rep.Reasons = append(rep.Reasons, fmt.Sprintf(
			"In %d%% of scans it was still above %d dBm although another of your APs was at least %d dB stronger. Phones stay connected to it there instead of roaming.",
			p, powerRoamTriggerDbm, powerRoamBetterDb))
	}

	fallback := ""
	if rep.Band != "2.4GHz" && r.weak > 0 {
		fallback = " 2.4 GHz did not cover all of those spots either."
		if r.weakCovered == r.weak {
			fallback = " 2.4 GHz did cover those spots, so devices can fall back to it."
		}
	}

	room := rep.Weakest - powerTargetDbm - powerSafetyDb
	switch {
	case r.missed > 0:
		rep.Verdict = powerGaps
		rep.Summary = "This band dropped out completely in places. Don't lower this band's power." + fallback
	case rep.Samples < powerMinSamples:
		rep.Verdict = powerCollecting
		rep.Summary = fmt.Sprintf("Keep walking: %d of %d samples.", rep.Samples, powerMinSamples)
	case rep.Weakest < powerTargetDbm:
		rep.Verdict = powerWeak
		rep.Summary = fmt.Sprintf("Below %d dBm at the weakest spots. Don't lower this band's power; if those spots matter, move the AP closer or add one.", powerTargetDbm) + fallback
		if len(rep.Reasons) > 0 {
			rep.Summary = fmt.Sprintf("Below %d dBm at the weakest spots, yet it overlaps another of your APs. Power can't fix both: move it towards the weak spots, away from the other AP.", powerTargetDbm) + fallback
		}
	case rep.Strongest-rep.Weakest < powerMinSpreadDb:
		rep.Verdict = powerCollecting
		rep.Summary = "The signal has barely changed. Walk to the furthest places that need WiFi."
	case room < powerSafetyDb:
		rep.Verdict = powerKeep
		rep.Summary = "The power fits the area you walked."
		if len(rep.Reasons) > 0 {
			rep.Verdict = powerMove
			rep.Summary = "No power to spare, but it overlaps another of your APs. Move them further apart instead of lowering the power."
		}
	default:
		rep.ReduceDb = min(room, powerMaxStepDb)
		band := strings.Replace(rep.Band, "GHz", " GHz", 1) // power is set per band
		change := fmt.Sprintf("by %d dB", rep.ReduceDb)
		if rep.TxPower > rep.ReduceDb {
			change += fmt.Sprintf(", from %d to %d dBm", rep.TxPower, rep.TxPower-rep.ReduceDb)
		}
		if len(rep.Reasons) > 0 {
			rep.Verdict = powerLower
			rep.Summary = "Louder than needed. Lower the " + band + " power " + change + ", or move it further from your other AP. Then walk again."
		} else {
			rep.Verdict = powerOptional
			rep.Summary = "The " + band + " power could be lowered " + change + ", but nothing measured here shows it causing a problem. It would mostly help your neighbours."
		}
	}
	return rep
}

// StartPowerSurvey begins a new walk for the connected network.
func (ws *WiFiService) StartPowerSurvey() (PowerSurveyStatus, error) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if !ws.scanning {
		return ws.powerSurvey.status(), fmt.Errorf("start scanning first")
	}
	if !ws.clientStats.Connected || ws.clientStats.SSID == "" {
		return ws.powerSurvey.status(), fmt.Errorf("connect to the network you want to check first")
	}
	ws.powerSurvey = newPowerSurvey(ws.clientStats.SSID, time.Now())
	return ws.powerSurvey.status(), nil
}

// StopPowerSurvey ends the walk and keeps its result.
func (ws *WiFiService) StopPowerSurvey() PowerSurveyStatus {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.powerSurvey != nil {
		ws.powerSurvey.running = false
	}
	return ws.powerSurvey.status()
}

// GetPowerSurvey returns the current or last walk.
func (ws *WiFiService) GetPowerSurvey() PowerSurveyStatus {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	return ws.powerSurvey.status()
}
