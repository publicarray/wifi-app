package main

import (
	"fmt"
	"strings"
)

// 802.11 Information Element parsers.
//
// Each parser takes the IE *body* bytes (i.e. without the 1-byte Element ID
// and 1-byte Length prefix) plus a *AccessPoint to populate. They are pure
// functions: no I/O, no platform-specific types. Both the Linux nl80211
// scanner and the optional macOS helper feed beacon IE bytes through these.
//
// Element ID assignments follow IEEE 802.11-2024 / Linux kernel
// include/linux/ieee80211.h. Element ID Extension assignments live under
// Element ID 255.

// parseInformationElements walks a concatenated IE TLV stream (Element ID +
// Length + body, repeated) and dispatches each element to the matching
// per-IE parser. Truncated trailing elements are silently dropped.
//
// Used by the macOS helper (which receives raw IE bytes from Apple80211) and
// is also useful for unit tests that exercise the parser stack end-to-end.
func parseInformationElements(buf []byte, ap *AccessPoint) {
	for len(buf) >= 2 {
		id := buf[0]
		length := int(buf[1])
		if 2+length > len(buf) {
			return
		}
		body := buf[2 : 2+length]
		// RSN (48) is handled here rather than in dispatchElement: the Linux
		// scanner derives security from nl80211's typed RSN struct and feeds
		// all IEs through dispatchElement, so parsing 48 there would clobber
		// its richer AKM strings. Windows and the macOS helper only have raw
		// IE bytes and come through this walker.
		if id == 48 {
			parseRSNIE(body, ap)
		} else {
			dispatchElement(id, body, ap)
		}
		buf = buf[2+length:]
	}
}

// dispatchElement routes a single IE body to the matching parser. Mirrors the
// switch in the linux scanner's parseCapabilitiesIEs.
func dispatchElement(id byte, body []byte, ap *AccessPoint) {
	switch id {
	case 5:
		parseTIM(body, ap)
	case 7:
		parseCountryIE(body, ap)
	case 11:
		parseBSSLoad(body, ap)
	case 35:
		parseTPCReport(body, ap)
	case 45:
		parseHTCapabilities(body, ap)
	case 54:
		parseMobilityDomain(body, ap)
	case 61:
		parseHTOperation(body, ap)
	case 70:
		parseRMCapabilities(body, ap)
	case 127:
		parseExtendedCapabilities(body, ap)
	case 191:
		parseVHTCapabilities(body, ap)
	case 192:
		parseVHTOperation(body, ap)
	case 221:
		parseVendorSpecificIE(body, ap)
	case 255:
		parseHECapabilities(body, ap)
	}
}

// parseBSSLoad reads the BSS Load IE (ID 11): Station Count (2 bytes LE) +
// Channel Utilization (1 byte, 0-255 mapped to 0-100 %) + Available Admission
// Capacity (2 bytes, unused here).
func parseBSSLoad(data []byte, ap *AccessPoint) {
	if len(data) < 3 {
		return
	}
	ap.BSSLoadStations = intPtr(int(uint16(data[0]) | uint16(data[1])<<8))
	ap.BSSLoadUtilization = intPtr(int(data[2]) * 100 / 255)
}

// parseMobilityDomain reads the Mobility Domain IE (ID 54): MDID (2 bytes) +
// FT Capability & Policy (1 byte). Presence in a beacon advertises Fast BSS
// Transition (802.11r) support.
func parseMobilityDomain(data []byte, ap *AccessPoint) {
	if len(data) < 2 {
		return
	}
	ap.FastRoaming = true
}

// parseRSNIE derives security type, pairwise ciphers, AKMs, and PMF from a
// raw RSN IE (ID 48) body: Version (2) + Group Cipher Suite (4) + Pairwise
// Count (2) + suites + AKM Count (2) + suites + RSN Capabilities (2).
// Used by backends that only have IE bytes (Windows, macOS helper); the Linux
// scanner uses nl80211's typed RSN data instead.
func parseRSNIE(data []byte, ap *AccessPoint) {
	if len(data) < 8 {
		ap.Security = "WPA2"
		return
	}

	groupCipher := ""
	if data[2] == 0x00 && data[3] == 0x0F && data[4] == 0xAC {
		switch data[5] {
		case 2:
			groupCipher = "TKIP"
		case 4:
			groupCipher = "CCMP"
		case 8:
			groupCipher = "GCMP"
		case 9:
			groupCipher = "GCMP-256"
		}
	}

	offset := 6
	if len(data) < offset+2 {
		ap.Security = "WPA2"
		return
	}

	pairwiseCount := uint16(data[offset]) | uint16(data[offset+1])<<8
	offset += 2

	pairwiseCiphers := []string{}
	for i := uint16(0); i < pairwiseCount && offset+4 <= len(data); i++ {
		if data[offset] == 0x00 && data[offset+1] == 0x0F && data[offset+2] == 0xAC {
			switch data[offset+3] {
			case 2:
				pairwiseCiphers = append(pairwiseCiphers, "TKIP")
			case 4:
				pairwiseCiphers = append(pairwiseCiphers, "CCMP")
			case 8:
				pairwiseCiphers = append(pairwiseCiphers, "GCMP")
			case 9:
				pairwiseCiphers = append(pairwiseCiphers, "GCMP-256")
			}
		}
		offset += 4
	}

	if len(data) < offset+2 {
		ap.Security = "WPA2"
		ap.SecurityCiphers = pairwiseCiphers
		return
	}

	akmCount := uint16(data[offset]) | uint16(data[offset+1])<<8
	offset += 2

	authMethods := []string{}
	securityType := "WPA2"

	for i := uint16(0); i < akmCount && offset+4 <= len(data); i++ {
		if data[offset] == 0x00 && data[offset+1] == 0x0F && data[offset+2] == 0xAC {
			switch data[offset+3] {
			case 1:
				authMethods = append(authMethods, "EAP")
			case 2:
				authMethods = append(authMethods, "PSK")
			case 3:
				authMethods = append(authMethods, "FT-EAP")
				ap.FastRoaming = true
			case 4:
				authMethods = append(authMethods, "FT-PSK")
				ap.FastRoaming = true
			case 5:
				authMethods = append(authMethods, "EAP-SHA256")
			case 6:
				authMethods = append(authMethods, "PSK-SHA256")
			case 8:
				authMethods = append(authMethods, "SAE")
				securityType = "WPA3"
			case 9:
				authMethods = append(authMethods, "FT-SAE")
				securityType = "WPA3"
				ap.FastRoaming = true
			case 12:
				authMethods = append(authMethods, "EAP-SUITE-B")
				securityType = "WPA3-Enterprise"
			case 13:
				authMethods = append(authMethods, "EAP-SUITE-B-192")
				securityType = "WPA3-Enterprise"
			case 18:
				authMethods = append(authMethods, "OWE")
				securityType = "OWE"
			}
		}
		offset += 4
	}

	if len(data) >= offset+2 {
		rsnCaps := uint16(data[offset]) | uint16(data[offset+1])<<8

		mfpCapable := (rsnCaps & 0x0080) != 0
		mfpRequired := (rsnCaps & 0x0040) != 0

		if mfpRequired {
			ap.PMF = "Required"
		} else if mfpCapable {
			ap.PMF = "Optional"
		} else {
			ap.PMF = "Disabled"
		}
	}

	ap.Security = securityType
	ap.SecurityCiphers = pairwiseCiphers
	ap.AuthMethods = authMethods
	if groupCipher != "" && len(ap.SecurityCiphers) == 0 {
		ap.SecurityCiphers = []string{groupCipher}
	}
}

func parseHTCapabilities(data []byte, ap *AccessPoint) {
	// HT Capabilities IE (ID 45) per IEEE 802.11-2020 section 9.4.2.55
	// Structure: HT Capability Info (2) + A-MPDU Params (1) + Supported MCS Set (16) + ...
	if len(data) < 3 {
		return
	}

	ap.Capabilities = appendUnique(ap.Capabilities, "HT")

	capabilities := uint16(data[0]) | uint16(data[1])<<8

	// Bit 1: Supported Channel Width Set (0=20MHz only, 1=20MHz and 40MHz)
	if (capabilities & 0x02) != 0 {
		if ap.ChannelWidth < 40 {
			ap.ChannelWidth = 40
		}
	}

	// Supported MCS Set is at bytes 3-18 (16 bytes)
	// Bytes 3-12: RX MCS Bitmask (10 bytes = 80 bits for MCS 0-79)
	// Each spatial stream supports MCS 0-7, so 8 MCS indexes per stream.
	if len(data) >= 7 {
		rxMcsBitmask := data[3:7]
		maxStream := 0
		for ss := 0; ss < 4; ss++ {
			if rxMcsBitmask[ss] != 0 {
				maxStream = ss + 1
			}
		}
		if maxStream > ap.MIMOStreams {
			ap.MIMOStreams = maxStream
		}
	}
}

func parseVHTCapabilities(data []byte, ap *AccessPoint) {
	// VHT Capabilities IE (ID 191) per IEEE 802.11-2020 section 9.4.2.157
	// Structure: VHT Capabilities Info (4 bytes) + VHT Supported MCS Set (8 bytes) = 12 bytes
	if len(data) < 12 {
		return
	}

	ap.Capabilities = appendUnique(ap.Capabilities, "VHT")
	ap.Capabilities = appendUnique(ap.Capabilities, "WiFi5")

	// Bits 2-3: Supported Channel Width Set
	chanWidthSet := (data[0] >> 2) & 0x03
	switch chanWidthSet {
	case 1:
		ap.ChannelWidth = 160
	case 2:
		ap.ChannelWidth = 160
	}

	// MU Beamformer indication.
	if (data[2] & 0x08) != 0 {
		ap.MUMIMO = true
	}

	rxMcsMap := uint16(data[4]) | uint16(data[5])<<8
	maxStream := 0
	for ss := 0; ss < 8; ss++ {
		mcsVal := (rxMcsMap >> (ss * 2)) & 0x03
		if mcsVal != 3 {
			maxStream = ss + 1
		}
	}
	if maxStream > ap.MIMOStreams {
		ap.MIMOStreams = maxStream
	}

	if qam := vhtQAMFromMCSMap(rxMcsMap); qam > ap.QAMSupport {
		ap.QAMSupport = qam
	}

	rxHighest := int(uint16(data[6]) | uint16(data[7])<<8)
	txHighest := int(uint16(data[10]) | uint16(data[11])<<8)
	if ap.MaxPhyRate == 0 && rxHighest > 0 {
		ap.MaxPhyRate = rxHighest
	}
	if ap.MaxPhyRate == 0 && txHighest > 0 {
		ap.MaxPhyRate = txHighest
	}
}

// vhtQAMFromMCSMap derives the max modulation from the first supported
// spatial stream in a VHT MCS map: map value 0 = MCS 0-7 (64-QAM),
// 1/2 = MCS 0-8/0-9 (256-QAM), 3 = stream not supported.
func vhtQAMFromMCSMap(mcsMap uint16) int {
	for ss := 0; ss < 8; ss++ {
		switch (mcsMap >> (ss * 2)) & 0x03 {
		case 0:
			return 64
		case 1, 2:
			return 256
		}
	}
	return 64
}

func parseHECapabilities(data []byte, ap *AccessPoint) {
	// Element ID 255 carries an Extension ID in byte 0 that selects between
	// HE Capabilities (35), HE Operation (36), EHT Operation (106),
	// Spatial Reuse Parameter Set (39), Multi-Link (107) and EHT
	// Capabilities (108).
	if len(data) < 1 {
		return
	}
	switch data[0] {
	case 35:
		parseHECapabilitiesElement(data[1:], ap)
	case 36:
		parseHEOperation(data[1:], ap)
	case 39:
		parseSpatialReuse(data[1:], ap)
	case 106:
		parseEHTOperation(data[1:], ap)
	case 107:
		parseMultiLinkElement(data[1:], ap)
	case 108:
		parseEHTCapabilitiesElement(data[1:], ap)
	}
}

func parseHECapabilitiesElement(data []byte, ap *AccessPoint) {
	// HE Capabilities Element per IEEE 802.11ax-2021 section 9.4.2.242
	// Structure: HE MAC Caps (6) + HE PHY Caps (11) + Supported MCS / NSS Set + PPE Thresholds
	if len(data) < 17 {
		return
	}

	ap.Capabilities = appendUnique(ap.Capabilities, "HE")
	ap.Capabilities = appendUnique(ap.Capabilities, "WiFi6")

	// HE MAC Capabilities byte 0: B1 = TWT Requester, B2 = TWT Responder.
	if (data[0] & 0x06) != 0 {
		ap.TWTSupport = true
	}

	// HE AP supports DL OFDMA by spec; mark true on HE Capabilities IE.
	ap.OFDMADownlink = true
	if len(data) >= 4 && (data[3]&0x04) != 0 {
		ap.OFDMAUplink = true
	}

	phyCap := data[6:17]
	// B22/B23 = full/partial bandwidth UL MU-MIMO, B33 = MU Beamformer (DL).
	if (phyCap[2]&0xC0) != 0 || (phyCap[4]&0x02) != 0 {
		ap.MUMIMO = true
	}

	if len(data) >= 19 {
		rxMcsMap := uint16(data[17]) | uint16(data[18])<<8
		maxStream := 0
		for ss := 0; ss < 8; ss++ {
			mcsVal := (rxMcsMap >> (ss * 2)) & 0x03
			if mcsVal != 3 {
				maxStream = ss + 1
			}
		}
		if maxStream > ap.MIMOStreams {
			ap.MIMOStreams = maxStream
		}
		// HE-MCS 10 and 11 are the 1024-QAM rates; 9 and below top out at 256.
		qam := 256
		if maxHEMCSFromMap(rxMcsMap) >= 10 {
			qam = 1024
		}
		if qam > ap.QAMSupport {
			ap.QAMSupport = qam
		}
		if rate := maxPhyRateFromHEMCS(ap.ChannelWidth, maxHEMCSFromMap(rxMcsMap), maxStream); rate > 0 {
			ap.MaxPhyRate = rate
		}
	}
}

func parseHEOperation(data []byte, ap *AccessPoint) {
	// HE Operation Element per IEEE 802.11ax-2021 section 9.4.2.243.
	// Structure: HE Operation Parameters (3) + BSS Color Information (1) +
	// Basic HE-MCS and NSS Set (2) + optional fields announced by the
	// parameters. Byte 3, bits 0-5 = BSS Color (0-63).
	if len(data) < 4 {
		return
	}
	ap.BSSColor = int(data[3] & 0x3F)

	if data[2]&0x02 == 0 { // B17: 6 GHz Operation Information present
		return
	}
	offset := 6
	if data[1]&0x40 != 0 { // B14: VHT Operation Information present
		offset += 3
	}
	if data[1]&0x80 != 0 { // B15: Co-Hosted BSS, adds Max Co-Hosted BSSID Indicator
		offset++
	}
	// 6 GHz beacons carry no HT/VHT elements, so this is where the width is.
	// Primary Channel (1) + Control (1, B0-B1 = width) + centre channels + rate.
	if len(data) >= offset+5 {
		widenChannel(ap, 20<<(data[offset+1]&0x03))
	}
}

// widenChannel raises the channel width, and the maximum rate already worked
// out for the narrower one along with it.
func widenChannel(ap *AccessPoint, width int) {
	old := max(ap.ChannelWidth, 20)
	if width <= old {
		return
	}
	ap.ChannelWidth = width
	ap.MaxPhyRate = ap.MaxPhyRate * width / old
}

// parseSpatialReuse reads the Spatial Reuse Parameter Set element (IEEE
// 802.11ax-2021 section 9.4.2.252). SR Control B1 = non-SRG OBSS PD SR
// disallowed, B3 = SRG information (its own OBSS PD range) present.
func parseSpatialReuse(data []byte, ap *AccessPoint) {
	if len(data) < 1 {
		return
	}
	ap.OBSSPD = data[0]&0x02 == 0 || data[0]&0x08 != 0
}

func parseEHTCapabilitiesElement(data []byte, ap *AccessPoint) {
	ap.Capabilities = appendUnique(ap.Capabilities, "WiFi7")

	if ap.QAMSupport < 4096 {
		ap.QAMSupport = 4096
	}

	if maxMcs := parseEHTMaxMCS(data); maxMcs > 0 {
		streams := ap.MIMOStreams
		if streams <= 0 {
			streams = 1
		}
		if rate := maxPhyRateFromHEMCS(ap.ChannelWidth, maxMcs, streams); rate > 0 {
			ap.MaxPhyRate = rate
		}
	}
}

func parseEHTOperation(data []byte, ap *AccessPoint) {
	// EHT Operation Element per IEEE 802.11be section 9.4.2.311: Parameters
	// (1, B0 = operation information present) + Basic EHT-MCS and NSS Set (4) +
	// Control (1, B0-B2 = width: 20, 40, 80, 160, 320) + centre channels (2).
	if len(data) < 8 || data[0]&0x01 == 0 {
		return
	}
	if w := data[5] & 0x07; w <= 4 {
		widenChannel(ap, 20<<w)
	}
}

// parseMultiLinkElement reads a Multi-Link Element (Element ID Extension 107)
// per IEEE 802.11be / 802.11-2024 section 9.4.2.312. A Basic Multi-Link
// Element (Type 0) in a beacon advertises that the AP is part of an MLD
// (Multi-Link Device), i.e. MLO is supported. We don't decode the Common
// Info / Link Info bodies — presence alone is enough for the UI.
func parseMultiLinkElement(data []byte, ap *AccessPoint) {
	if len(data) < 2 {
		return
	}
	if (data[0] & 0x07) == 0 {
		ap.MLO = true
	}
}

func parseTIM(data []byte, ap *AccessPoint) {
	// DTIM count (0), DTIM period (1), bitmap control (2), partial virtual bitmap...
	if len(data) < 2 {
		return
	}
	ap.DTIM = int(data[1])
}

func parseEHTMaxMCS(data []byte) int {
	for i := 2; i+1 < len(data); i++ {
		mcsMap := uint16(data[i]) | uint16(data[i+1])<<8
		if max := maxHEMCSFromMap(mcsMap); max > 0 {
			return max
		}
	}
	return 0
}

func parseTPCReport(data []byte, ap *AccessPoint) {
	// TPC Report IE (ID 35): TX Power (1 byte) + Link Margin (1 byte).
	if len(data) < 2 {
		return
	}
	ap.TxPower = int(int8(data[0]))
}

func parseRMCapabilities(data []byte, ap *AccessPoint) {
	// RM Enabled Capabilities IE (ID 70). Byte 0, bit 1 = Neighbor Report (802.11k).
	if len(data) < 1 {
		return
	}
	if (data[0] & 0x02) != 0 {
		ap.NeighborReport = true
	}
}

func parseHTOperation(data []byte, ap *AccessPoint) {
	// HT Operation IE (ID 61). Byte 0 = Primary Channel, byte 1 carries STA
	// Channel Width.
	if len(data) < 2 {
		return
	}
	if ap.Channel == 0 && data[0] != 0 {
		ap.Channel = int(data[0])
	}
	if (data[1]&0x04)>>2 == 1 {
		if ap.ChannelWidth < 40 {
			ap.ChannelWidth = 40
		}
	}
}

func parseVHTOperation(data []byte, ap *AccessPoint) {
	// VHT Operation IE (ID 192). Byte 0: Channel Width.
	if len(data) < 1 {
		return
	}
	switch data[0] {
	case 1:
		ap.ChannelWidth = 80
	case 2, 3:
		ap.ChannelWidth = 160
	}
}

func parseExtendedCapabilities(data []byte, ap *AccessPoint) {
	// Extended Capabilities IE (ID 127). Bit-indexed, LSB-first per byte.
	if len(data) >= 1 {
		// Bit 6: S-PSMP Support (U-APSD coexistence).
		if (data[0] & 0x40) != 0 {
			ap.UAPSD = true
		}
	}
	if len(data) >= 3 {
		// Bit 19: BSS Transition (802.11v).
		if (data[2] & 0x08) != 0 {
			ap.BSSTransition = true
		}
	}
}

func parseCountryIE(data []byte, ap *AccessPoint) {
	// Two-letter ISO code, then an environment byte (' ', 'I' or 'O') that is
	// not part of the code.
	if len(data) < 2 {
		return
	}
	ap.CountryCode = strings.ToUpper(string(data[:2]))
}

func parseVendorSpecificIE(data []byte, ap *AccessPoint) {
	if len(data) < 4 {
		return
	}
	oui := fmt.Sprintf("%02X:%02X:%02X", data[0], data[1], data[2])
	switch oui {
	case "00:50:F2":
		switch data[3] {
		case 0x04:
			ap.WPS = true
		case 0x02:
			ap.QoSSupport = true
			// WMM Parameter/Information Element: OUI(3) + Type(1) +
			// Subtype(1) + Version(1) + QoS Info(1). QoS Info bit 7 = U-APSD.
			if len(data) >= 7 && (data[6]&0x80) != 0 {
				ap.UAPSD = true
			}
		case 0x01:
			if ap.Security == "" || ap.Security == "Open" || ap.Security == "WEP" {
				ap.Security = "WPA"
			}
		}
	case "00:0F:AC":
		if len(data) >= 5 && data[4] == 0x13 {
			ap.APName = string(data[5:])
		}
	}
}
