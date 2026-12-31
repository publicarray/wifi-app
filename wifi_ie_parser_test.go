package main

import (
	"encoding/hex"
	"testing"
)

// buildIE produces a single Element ID + Length + body TLV stream.
func buildIE(id byte, body []byte) []byte {
	out := make([]byte, 0, 2+len(body))
	out = append(out, id, byte(len(body)))
	out = append(out, body...)
	return out
}

// concatIEs glues several TLVs back-to-back, the way Apple80211 returns the
// "IE" CFData blob.
func concatIEs(ies ...[]byte) []byte {
	var out []byte
	for _, ie := range ies {
		out = append(out, ie...)
	}
	return out
}

func TestParseInformationElements_HEOperationBSSColor(t *testing.T) {
	// Element ID 255 + Ext-ID 36 (HE Operation). Body bytes:
	//   [0..2] HE Operation Parameters, [3] BSS Color Information.
	// BSS Color value = 0x2A (42); upper bits unused for our purposes.
	heOp := buildIE(255, []byte{
		36, 0x00, 0x00, 0x00, 0x2A, 0x00, 0x00,
	})

	var ap AccessPoint
	parseInformationElements(heOp, &ap)
	if ap.BSSColor != 42 {
		t.Errorf("BSSColor = %d, want 42", ap.BSSColor)
	}
}

func TestParseInformationElements_ExtendedCaps_BSSTransition(t *testing.T) {
	// Extended Capabilities (ID 127). Bit 19 (BSS Transition, 802.11v) lives
	// in byte 2 bit 3 -> 0x08.
	ext := buildIE(127, []byte{0x00, 0x00, 0x08})

	var ap AccessPoint
	parseInformationElements(ext, &ap)
	if !ap.BSSTransition {
		t.Errorf("BSSTransition not detected from byte 2 bit 3")
	}
}

func TestParseInformationElements_RMCapabilities_NeighborReport(t *testing.T) {
	// RM Enabled Capabilities (ID 70). Byte 0 bit 1 -> 0x02 means Neighbor
	// Report (802.11k) is supported.
	rm := buildIE(70, []byte{0x02})

	var ap AccessPoint
	parseInformationElements(rm, &ap)
	if !ap.NeighborReport {
		t.Errorf("NeighborReport not detected")
	}
}

func TestParseInformationElements_TIM_DTIMPeriod(t *testing.T) {
	// TIM (ID 5). Byte 1 = DTIM Period.
	tim := buildIE(5, []byte{0x00, 0x03, 0x00})

	var ap AccessPoint
	parseInformationElements(tim, &ap)
	if ap.DTIM != 3 {
		t.Errorf("DTIM = %d, want 3", ap.DTIM)
	}
}

func TestParseInformationElements_VendorSpecific_WPS(t *testing.T) {
	// WPS lives in a Microsoft vendor-specific IE (OUI 00:50:F2, Type 0x04).
	wps := buildIE(221, []byte{0x00, 0x50, 0xF2, 0x04})

	var ap AccessPoint
	parseInformationElements(wps, &ap)
	if !ap.WPS {
		t.Errorf("WPS not detected from OUI/type tag")
	}
}

func TestParseInformationElements_StreamMixed(t *testing.T) {
	// Real-world beacons concatenate many IEs. Make sure the walker handles
	// a multi-element stream and populates several fields independently.
	stream := concatIEs(
		buildIE(7, []byte{'U', 'S', 'I'}),                      // Country = "US", indoor
		buildIE(70, []byte{0x02}),                              // RM: Neighbor Report
		buildIE(127, []byte{0x00, 0x00, 0x08}),                 // Extended Caps: BSS Transition
		buildIE(5, []byte{0x00, 0x02, 0x00}),                   // TIM: DTIM = 2
		buildIE(255, []byte{36, 0x00, 0x00, 0x00, 0x05, 0, 0}), // HE Operation: BSSColor = 5
	)

	var ap AccessPoint
	parseInformationElements(stream, &ap)

	// The third IE byte (operating environment) is not part of the code.
	if ap.CountryCode != "US" {
		t.Errorf("CountryCode = %q, want %q", ap.CountryCode, "US")
	}
	if !ap.NeighborReport {
		t.Errorf("NeighborReport not set")
	}
	if !ap.BSSTransition {
		t.Errorf("BSSTransition not set")
	}
	if ap.DTIM != 2 {
		t.Errorf("DTIM = %d, want 2", ap.DTIM)
	}
	if ap.BSSColor != 5 {
		t.Errorf("BSSColor = %d, want 5", ap.BSSColor)
	}
}

func TestParseInformationElements_TruncatedTrailing(t *testing.T) {
	// A trailing element with a length longer than the remaining bytes must
	// be dropped silently — never panic, never partial-parse.
	rm := buildIE(70, []byte{0x02})
	truncated := append(rm, 127, 50, 0x00) // claims 50 bytes, has 1
	var ap AccessPoint
	parseInformationElements(truncated, &ap)
	if !ap.NeighborReport {
		t.Errorf("first IE must still parse before truncated tail")
	}
}

func TestParseInformationElements_BSSLoad(t *testing.T) {
	// BSS Load (ID 11): stations=5 (LE), utilization=128/255 -> 50 %.
	load := buildIE(11, []byte{0x05, 0x00, 0x80, 0x00, 0x00})

	var ap AccessPoint
	parseInformationElements(load, &ap)
	if ap.BSSLoadStations == nil || *ap.BSSLoadStations != 5 {
		t.Errorf("BSSLoadStations = %v, want 5", ap.BSSLoadStations)
	}
	if ap.BSSLoadUtilization == nil || *ap.BSSLoadUtilization != 50 {
		t.Errorf("BSSLoadUtilization = %v, want 50", ap.BSSLoadUtilization)
	}
}

func TestParseInformationElements_MobilityDomain(t *testing.T) {
	// Mobility Domain (ID 54): MDID + FT capability byte.
	mde := buildIE(54, []byte{0x12, 0x34, 0x01})

	var ap AccessPoint
	parseInformationElements(mde, &ap)
	if !ap.FastRoaming {
		t.Errorf("FastRoaming not set from Mobility Domain IE")
	}
}

func TestParseInformationElements_RSN_WPA3SAE(t *testing.T) {
	// RSN (ID 48): version=1, group=CCMP, 1 pairwise (CCMP),
	// 2 AKMs (PSK + SAE), RSN caps with MFPC set (bit 7).
	rsn := buildIE(48, []byte{
		0x01, 0x00, // version
		0x00, 0x0F, 0xAC, 0x04, // group cipher CCMP
		0x01, 0x00, // pairwise count
		0x00, 0x0F, 0xAC, 0x04, // CCMP
		0x02, 0x00, // AKM count
		0x00, 0x0F, 0xAC, 0x02, // PSK
		0x00, 0x0F, 0xAC, 0x08, // SAE
		0x80, 0x00, // RSN caps: MFPC
	})

	var ap AccessPoint
	parseInformationElements(rsn, &ap)
	if ap.Security != "WPA3" {
		t.Errorf("Security = %q, want WPA3", ap.Security)
	}
	if len(ap.SecurityCiphers) != 1 || ap.SecurityCiphers[0] != "CCMP" {
		t.Errorf("SecurityCiphers = %v, want [CCMP]", ap.SecurityCiphers)
	}
	if len(ap.AuthMethods) != 2 || ap.AuthMethods[0] != "PSK" || ap.AuthMethods[1] != "SAE" {
		t.Errorf("AuthMethods = %v, want [PSK SAE]", ap.AuthMethods)
	}
	if ap.PMF != "Optional" {
		t.Errorf("PMF = %q, want Optional", ap.PMF)
	}
}

func TestParseInformationElements_WMM_UAPSD(t *testing.T) {
	// WMM Parameter Element: OUI 00:50:F2, Type 2, Subtype 1, Version 1,
	// QoS Info with U-APSD bit (0x80) set.
	wmm := buildIE(221, []byte{0x00, 0x50, 0xF2, 0x02, 0x01, 0x01, 0x80})

	var ap AccessPoint
	parseInformationElements(wmm, &ap)
	if !ap.QoSSupport {
		t.Errorf("QoSSupport not set from WMM IE")
	}
	if !ap.UAPSD {
		t.Errorf("UAPSD not set from WMM QoS Info bit 7")
	}
}

func TestParseInformationElements_HTOperation_ChannelFallback(t *testing.T) {
	// HT Operation (ID 61): primary channel 11, no 40 MHz.
	htOp := buildIE(61, []byte{0x0B, 0x00, 0x00, 0x00, 0x00})

	var ap AccessPoint
	parseInformationElements(htOp, &ap)
	if ap.Channel != 11 {
		t.Errorf("Channel = %d, want 11 (HT Operation fallback)", ap.Channel)
	}

	// An already-known channel must not be overwritten.
	ap2 := AccessPoint{Channel: 6}
	parseInformationElements(htOp, &ap2)
	if ap2.Channel != 6 {
		t.Errorf("Channel = %d, want 6 (existing value preserved)", ap2.Channel)
	}
}

func TestParseInformationElements_HECaps_TWT(t *testing.T) {
	// HE Capabilities (ext-ID 35): MAC caps byte 0 with TWT Responder (B2).
	body := make([]byte, 20)
	body[0] = 35   // extension ID
	body[1] = 0x04 // HE MAC caps byte 0: TWT Responder
	he := buildIE(255, body)

	var ap AccessPoint
	parseInformationElements(he, &ap)
	if !ap.TWTSupport {
		t.Errorf("TWTSupport not set from HE MAC caps B2")
	}
}

func TestParseInformationElements_BeaconHexFromHelper(t *testing.T) {
	// Sanity-check the helper's expected wire format: hex-decoded IE bytes
	// flow through parseInformationElements unchanged. Synthesises what the
	// macOS helper would emit as ie_hex for a tiny beacon.
	hexStr := "" +
		"0703555320" + // Country IE: ID=7, Len=3, body="US "
		"460102" + //    RM Enabled Capabilities (Neighbor Report)
		"7f03000008" + //Extended Capabilities (BSS Transition)
		"050300020a" //  TIM (DTIM=2)

	raw, err := hex.DecodeString(hexStr)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	var ap AccessPoint
	parseInformationElements(raw, &ap)
	if ap.CountryCode != "US" || !ap.NeighborReport || !ap.BSSTransition || ap.DTIM != 2 {
		t.Errorf("ap = %+v", ap)
	}
}

func TestParseInformationElements_HECapsFromRealAP(t *testing.T) {
	// Captured from a UniFi U6-class AP: 2 streams, HE-MCS 0-11, MU beamformer.
	he := []byte{35,
		0x01, 0x00, 0x08, 0x1a, 0x44, 0x10, // MAC caps
		0x04, 0x20, 0xce, 0x92, 0x6f, 0x09, 0xaf, 0x08, 0x11, 0x0c, 0x00, // PHY caps
		0xfa, 0xff, 0xfa, 0xff, // RX/TX MCS maps
	}
	var ap AccessPoint
	parseInformationElements(buildIE(255, he), &ap)
	if !ap.MUMIMO || ap.QAMSupport != 1024 || ap.MIMOStreams != 2 || ap.TWTSupport {
		t.Errorf("MUMIMO=%v QAM=%d streams=%d TWT=%v, want true 1024 2 false",
			ap.MUMIMO, ap.QAMSupport, ap.MIMOStreams, ap.TWTSupport)
	}

	// Same radio without any MU-MIMO bits and limited to HE-MCS 0-9. The
	// Doppler (byte 2, 0x10) and beamformee-STS (byte 4) bits stay set.
	he[1+6+2] = 0x1e
	he[1+6+4] = 0x6d
	he[18], he[19] = 0xf5, 0xff
	ap = AccessPoint{}
	parseInformationElements(buildIE(255, he), &ap)
	if ap.MUMIMO || ap.QAMSupport != 256 {
		t.Errorf("MUMIMO=%v QAM=%d, want false 256", ap.MUMIMO, ap.QAMSupport)
	}
}

func TestParseInformationElements_SpatialReuse(t *testing.T) {
	for control, want := range map[byte]bool{
		0x03: false, // everything disallowed (as sent by the AP above)
		0x01: true,  // non-SRG OBSS PD allowed
		0x0a: true,  // non-SRG disallowed, but an SRG range is given
	} {
		var ap AccessPoint
		parseInformationElements(buildIE(255, []byte{39, control}), &ap)
		if ap.OBSSPD != want {
			t.Errorf("SR control %#02x: OBSSPD = %v, want %v", control, ap.OBSSPD, want)
		}
	}
}

func TestParseInformationElements_TPCReport(t *testing.T) {
	var ap AccessPoint
	parseInformationElements(concatIEs(
		buildIE(35, []byte{22, 0}),      // TPC Report: 22 dBm
		buildIE(38, []byte{1, 0, 5, 7}), // Measurement Request, not TX power
	), &ap)
	if ap.TxPower != 22 {
		t.Errorf("TxPower = %d, want 22", ap.TxPower)
	}
}

func TestParseInformationElements_6GHzWidth(t *testing.T) {
	heOp := func(flags byte, extra []byte, control byte) []byte {
		body := []byte{36, 0, flags, 0x02, 0x2A, 0xFC, 0xFF}
		body = append(body, extra...)
		return buildIE(255, append(body, 37, control, 39, 47, 0))
	}
	ehtOp := func(params, control byte) []byte {
		return buildIE(255, []byte{106, params, 0x44, 0x44, 0x44, 0x44, control, 0, 0})
	}
	cases := []struct {
		name string
		ies  []byte
		want int
	}{
		{"HE 160", heOp(0, nil, 3), 160},
		{"HE 80 after VHT info and co-hosted", heOp(0xC0, []byte{1, 2, 3, 4}, 2), 80},
		{"HE 20", heOp(0, nil, 0), 20},
		{"EHT 320", concatIEs(heOp(0, nil, 3), ehtOp(1, 4)), 320},
		{"EHT without operation info", concatIEs(heOp(0, nil, 3), ehtOp(0, 4)), 160},
		{"truncated", buildIE(255, []byte{36, 0, 0, 0x02, 0x2A, 0xFC, 0xFF, 37, 3}), 20},
	}
	for _, c := range cases {
		ap := AccessPoint{ChannelWidth: 20, MaxPhyRate: 287}
		parseInformationElements(c.ies, &ap)
		if ap.ChannelWidth != c.want || ap.MaxPhyRate != 287*c.want/20 {
			t.Errorf("%s: width %d, rate %d; want %d, %d", c.name, ap.ChannelWidth, ap.MaxPhyRate, c.want, 287*c.want/20)
		}
	}
}
