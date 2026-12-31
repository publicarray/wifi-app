package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type airportParser struct {
	ouiLookup *OUILookup
}

// Regexes for the legacy `airport -I` output. Compiled once — these run on
// every scan tick on the fallback path. Shared with parseAirportConnectionInfo
// in wifi_scanner_darwin.go, which adds the phy-mode pattern it alone
// needs (keeping them here would trip staticcheck U1000 on non-darwin builds).
var (
	airportStateRegex   = regexp.MustCompile(`\s+state:\s+(\S+)`)
	airportSSIDRegex    = regexp.MustCompile(`\s+SSID:\s+(.+)`)
	airportBSSIDRegex   = regexp.MustCompile(`\s+BSSID:\s+([0-9a-fA-F:]+)`)
	airportChannelRegex = regexp.MustCompile(`\s+channel:\s+(\d+)(?:,\s*([+-]?\d+))?`)
	airportRSSIRegex    = regexp.MustCompile(`\s+agrCtlRSSI:\s+(-?\d+)`)
	airportNoiseRegex   = regexp.MustCompile(`\s+agrCtlNoise:\s+(-?\d+)`)
	airportRxRateRegex  = regexp.MustCompile(`\s+lastRxRate:\s+(\d+)`)
	airportTxRateRegex  = regexp.MustCompile(`\s+lastTxRate:\s+(\d+)`)
)

func (p *airportParser) ParseScan(output []byte) ([]AccessPoint, error) {
	entries, err := parsePlistArray(output)
	if err != nil {
		return nil, err
	}

	var aps []AccessPoint
	for _, entry := range entries {
		ssid := getString(entry, "SSID_STR", "SSID")
		bssid := getString(entry, "BSSID")
		// A missing BSSID is fatal (we can't identify the AP), but an empty
		// SSID is just a hidden network — keep it. The aggregation layer in
		// wifi_service.go.aggregateData buckets hidden APs by BSSID so each
		// shows up as its own row labelled "(hidden)" in the UI.
		if bssid == "" {
			continue
		}
		// airport emits unpadded octets ("0:1b:63:4:5:6"); zero-pad so OUI
		// lookups and cross-source AP matching work.
		if norm := normalizeMAC(bssid); norm != "" {
			bssid = norm
		}

		signal := getInt(entry, "RSSI")
		channel := getInt(entry, "CHANNEL")
		channelWidth := getInt(entry, "CHANNEL_WIDTH")
		if channelWidth == 0 {
			channelWidth = 20
		}
		freq := channelToFrequency(channel)
		band := frequencyToBand(freq)

		securityField := getJoinedString(entry, "SECURITY")
		security, ciphers, authMethods, pmf := parseAirportSecurity(securityField)

		ap := AccessPoint{
			SSID:            ssid,
			BSSID:           bssid,
			Channel:         channel,
			Frequency:       freq,
			Band:            band,
			Signal:          signal,
			SignalQuality:   signalToQuality(signal),
			Vendor:          p.ouiLookup.LookupBSSIDVendor(bssid),
			LastSeen:        time.Now(),
			Capabilities:    []string{},
			ChannelWidth:    channelWidth,
			Security:        security,
			SecurityCiphers: ciphers,
			AuthMethods:     authMethods,
			PMF:             pmf,
			CountryCode:     strings.ToUpper(getString(entry, "COUNTRY_CODE", "CC")),
			Noise:           getInt(entry, "NOISE"),
			DTIM:            getIntAny(entry, "DTIM", "DTIM_PERIOD", "DTIM_INTERVAL"),
		}

		if getBool(entry, "HT") {
			ap.Capabilities = appendUnique(ap.Capabilities, "HT")
		}
		if getBool(entry, "VHT") {
			ap.Capabilities = appendUnique(ap.Capabilities, "VHT")
		}
		if getBool(entry, "HE") {
			ap.Capabilities = appendUnique(ap.Capabilities, "HE")
			ap.OFDMADownlink = true
		}

		if ap.Noise != 0 {
			ap.SNR = ap.Signal - ap.Noise
		}
		ap.DFS = isDFSChannel(ap.Channel)
		if ap.Security == "" {
			ap.Security = "Open"
		}
		aps = append(aps, ap)
	}

	return aps, nil
}

func (p *airportParser) ParseLink(output []byte) (map[string]string, error) {
	info := make(map[string]string)
	lines := strings.Split(string(output), "\n")

	connected := false
	for _, line := range lines {
		if matches := airportStateRegex.FindStringSubmatch(line); matches != nil {
			connected = matches[1] == "running"
		}
		if matches := airportSSIDRegex.FindStringSubmatch(line); matches != nil {
			info["ssid"] = matches[1]
		}
		if matches := airportBSSIDRegex.FindStringSubmatch(line); matches != nil {
			if norm := normalizeMAC(matches[1]); norm != "" {
				info["bssid"] = norm
			} else {
				info["bssid"] = matches[1]
			}
		}
		if matches := airportRSSIRegex.FindStringSubmatch(line); matches != nil {
			info["signal"] = matches[1]
			info["signal_avg"] = matches[1]
		}
		if matches := airportRxRateRegex.FindStringSubmatch(line); matches != nil {
			info["rx_bitrate"] = matches[1]
		}
		if matches := airportTxRateRegex.FindStringSubmatch(line); matches != nil {
			info["tx_bitrate"] = matches[1]
		}
		if matches := airportChannelRegex.FindStringSubmatch(line); matches != nil {
			info["channel"] = matches[1]
			if width := airportChannelWidth(matches[2]); width != 0 {
				info["channel_width"] = strconv.Itoa(width)
			}
		}
	}

	if !connected {
		info["connected"] = "false"
		return info, nil
	}

	info["connected"] = "true"
	return info, nil
}

func (p *airportParser) ParseStation(output []byte) (map[string]string, error) {
	stats := make(map[string]string)
	lines := strings.Split(string(output), "\n")

	connected := false
	for _, line := range lines {
		if matches := airportStateRegex.FindStringSubmatch(line); matches != nil {
			connected = matches[1] == "running"
		}
		if matches := airportBSSIDRegex.FindStringSubmatch(line); matches != nil {
			if norm := normalizeMAC(matches[1]); norm != "" {
				stats["bssid"] = norm
			} else {
				stats["bssid"] = matches[1]
			}
		}
		if matches := airportRxRateRegex.FindStringSubmatch(line); matches != nil {
			stats["rx_bitrate"] = matches[1]
		}
		if matches := airportTxRateRegex.FindStringSubmatch(line); matches != nil {
			stats["tx_bitrate"] = matches[1]
		}
		if matches := airportRSSIRegex.FindStringSubmatch(line); matches != nil {
			stats["signal"] = matches[1]
			stats["signal_avg"] = matches[1]
		}
		if matches := airportNoiseRegex.FindStringSubmatch(line); matches != nil {
			stats["noise"] = matches[1]
			if signal, exists := stats["signal"]; exists {
				if noise, err := strconv.Atoi(matches[1]); err == nil {
					if signalVal, err := strconv.Atoi(signal); err == nil {
						stats["snr"] = fmt.Sprintf("%d", signalVal-noise)
					}
				}
			}
		}
	}

	if !connected {
		stats["connected"] = "false"
		return stats, nil
	}

	stats["connected"] = "true"
	return stats, nil
}

func parseAirportSecurity(security string) (string, []string, []string, string) {
	sec := strings.TrimSpace(security)
	if sec == "" {
		return "Open", nil, nil, "Disabled"
	}
	upper := strings.ToUpper(sec)
	securityType := ""
	switch {
	case strings.Contains(upper, "WPA3") || strings.Contains(upper, "SAE"):
		securityType = "WPA3"
	case strings.Contains(upper, "WPA2"):
		securityType = "WPA2"
	case strings.Contains(upper, "WPA"):
		securityType = "WPA"
	case strings.Contains(upper, "WEP"):
		securityType = "WEP"
	case strings.Contains(upper, "OWE"):
		securityType = "OWE"
	case strings.Contains(upper, "OPEN"):
		securityType = "Open"
	default:
		securityType = "Open"
	}

	var ciphers []string
	var authMethods []string
	for _, token := range []string{"AES", "CCMP", "TKIP", "GCMP"} {
		if strings.Contains(upper, token) {
			ciphers = appendUnique(ciphers, token)
		}
	}
	for _, token := range []string{"PSK", "SAE", "EAP", "8021X"} {
		if strings.Contains(upper, token) {
			authMethods = appendUnique(authMethods, token)
		}
	}

	pmf := "Disabled"
	if strings.Contains(upper, "MFP") || strings.Contains(upper, "PMF") {
		if strings.Contains(upper, "REQUIRED") {
			pmf = "Required"
		} else {
			pmf = "Optional"
		}
	}

	return securityType, ciphers, authMethods, pmf
}

// parsePlistArray returns the dictionaries in the plist's top-level array.
func parsePlistArray(data []byte) ([]map[string]interface{}, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "array" {
			continue
		}
		value, err := parsePlistValue(decoder, start)
		if err != nil {
			return nil, err
		}
		var result []map[string]interface{}
		for _, item := range value.([]interface{}) {
			if entry, ok := item.(map[string]interface{}); ok {
				result = append(result, entry)
			}
		}
		return result, nil
	}
}

// parsePlistValue decodes one plist element whose start tag has been read.
// Arrays and dictionaries nest: scan entries carry both (rates, per-IE
// dictionaries), and their contents must not end the entry around them.
func parsePlistValue(decoder *xml.Decoder, start xml.StartElement) (interface{}, error) {
	switch start.Name.Local {
	case "array", "dict":
	case "true", "false":
		return start.Name.Local == "true", decoder.Skip()
	default:
		text, err := readCharData(decoder)
		return castPlistValue(start.Name.Local, text), err
	}

	items := []interface{}{}
	entry := map[string]interface{}{}
	key := ""
	for {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		switch elem := token.(type) {
		case xml.StartElement:
			if elem.Name.Local == "key" {
				if key, err = readCharData(decoder); err != nil {
					return nil, err
				}
				continue
			}
			value, err := parsePlistValue(decoder, elem)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
			if key != "" {
				entry[key] = value
				key = ""
			}
		case xml.EndElement:
			if start.Name.Local == "dict" {
				return entry, nil
			}
			return items, nil
		}
	}
}

func readCharData(decoder *xml.Decoder) (string, error) {
	var value strings.Builder
	for {
		token, err := decoder.Token()
		if err != nil {
			return value.String(), err
		}
		switch t := token.(type) {
		case xml.CharData:
			value.Write([]byte(t))
		case xml.EndElement:
			return strings.TrimSpace(value.String()), nil
		}
	}
}

func castPlistValue(kind string, value string) interface{} {
	switch kind {
	case "integer":
		if i, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
			return i
		}
	case "real":
		if f, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
			return f
		}
	case "date":
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(value)); err == nil {
			return t
		}
	}
	return strings.TrimSpace(value)
}

func getString(entry map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		if value, ok := entry[key]; ok {
			switch v := value.(type) {
			case string:
				return v
			case fmt.Stringer:
				return v.String()
			}
		}
	}
	return ""
}

func getJoinedString(entry map[string]interface{}, key string) string {
	if value, ok := entry[key]; ok {
		switch v := value.(type) {
		case string:
			return v
		case []interface{}:
			parts := make([]string, 0, len(v))
			for _, item := range v {
				parts = append(parts, fmt.Sprint(item))
			}
			return strings.Join(parts, " ")
		}
	}
	return ""
}

func getInt(entry map[string]interface{}, key string) int {
	if value, ok := entry[key]; ok {
		switch v := value.(type) {
		case int:
			return v
		case int64:
			return int(v)
		case float64:
			return int(v)
		case string:
			if i, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return i
			}
		}
	}
	return 0
}

func getIntAny(entry map[string]interface{}, keys ...string) int {
	for _, key := range keys {
		if value := getInt(entry, key); value != 0 {
			return value
		}
	}
	return 0
}

func getBool(entry map[string]interface{}, key string) bool {
	if value, ok := entry[key]; ok {
		switch v := value.(type) {
		case bool:
			return v
		case string:
			return strings.EqualFold(v, "true") || v == "1" || strings.EqualFold(v, "yes")
		case int:
			return v != 0
		}
	}
	return false
}

// airportChannelWidth interprets the number after the comma in airport's
// "channel: 36,80". It is either a width in MHz or, for 40 MHz channels, the
// side the second channel is on (1 or -1). Returns 0 when unknown.
func airportChannelWidth(value string) int {
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	switch n {
	case 1, -1:
		return 40
	case 20, 40, 80, 160, 320:
		return n
	}
	return 0
}

// These match the channel notations of wdutil ("5g36/80") and
// system_profiler ("36 (5GHz, 80MHz)").
var (
	wdutilChannelRegex   = regexp.MustCompile(`(?i)^\s*(?:([256])g)?\s*(\d+)(?:\s*/\s*(\d+))?`)
	macChannelBandRegex  = regexp.MustCompile(`(?i)\b([256])\s*GHz`)
	macChannelWidthRegex = regexp.MustCompile(`(?i)(\d+)\s*MHz`)
)

// parseMacChannel splits a wdutil or system_profiler channel description into
// channel number, frequency and width. The band matters: 6 GHz reuses the
// channel numbers of the other bands. Values it can't find are 0.
func parseMacChannel(value string) (channel, freq, width int) {
	m := wdutilChannelRegex.FindStringSubmatch(value)
	if m == nil {
		return 0, 0, 0
	}
	channel, _ = strconv.Atoi(m[2])
	width, _ = strconv.Atoi(m[3])
	band := m[1]
	if b := macChannelBandRegex.FindStringSubmatch(value); b != nil {
		band = b[1]
	}
	if w := macChannelWidthRegex.FindStringSubmatch(value); w != nil {
		width, _ = strconv.Atoi(w[1])
	}
	freq = channelToFrequency(channel)
	if band == "6" {
		freq = 5950 + channel*5
		if channel == 2 {
			freq = Freq5935MHz // the one channel off the 5950 grid
		}
	}
	return channel, freq, width
}

// parseNetstatCounters reads an interface's totals from `netstat -ibn`.
// Columns are located from the right-hand end because the address column can
// be empty. ok is false when the interface has no counters.
func parseNetstatCounters(output, iface string) (stats trafficCounters, ok bool) {
	var header []string
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "Name" {
			header = fields
			continue
		}
		// The link-level row carries the interface totals; the per-address
		// rows repeat them or show "-".
		if header == nil || len(fields) < 3 || fields[0] != iface || !strings.HasPrefix(fields[2], "<Link") {
			continue
		}
		column := func(name string) uint64 {
			for i, h := range header {
				if h != name {
					continue
				}
				if j := len(fields) - (len(header) - i); j > 2 {
					n, err := strconv.ParseUint(fields[j], 10, 64)
					if err == nil {
						ok = true
					}
					return n
				}
			}
			return 0
		}
		stats = trafficCounters{
			rxBytes:   column("Ibytes"),
			txBytes:   column("Obytes"),
			rxPackets: column("Ipkts"),
			txPackets: column("Opkts"),
		}
		return stats, ok
	}
	return trafficCounters{}, false
}

type trafficCounters struct {
	rxBytes, txBytes, rxPackets, txPackets uint64
}
