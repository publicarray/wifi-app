package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// scanBackoffDelays are the delays between retry attempts when a scan fails.
// After exhausting these, the loop emits `scan:error` and waits out the next
// scan interval tick rather than thrashing the driver.
var scanBackoffDelays = []time.Duration{500 * time.Millisecond, 1 * time.Second, 2 * time.Second}

// apHistoryRetention bounds how long a BSSID's signal history is kept after
// it disappears from scans. Entries older than this are dropped on the next
// recordAPSignalHistoryLocked pass.
const apHistoryRetention = time.Hour

// apHistoryMaxPerAP is the hard ceiling on per-BSSID samples regardless of
// SignalHistorySize, to bound memory when many APs are visible.
const apHistoryMaxPerAP = 1500

// apSignalEntry holds the bounded sample series for one BSSID along with the
// most recently observed SSID (for legend labels) and the wall-clock time of
// the last observation (for retention GC).
type apSignalEntry struct {
	ssid     string
	points   []SignalDataPoint
	lastSeen time.Time
	busy     []int // latest channel utilisation readings, if the AP reports it
}

// A single utilisation reading swings with every download, so advice needs
// about a minute of them.
const busyAdviceSamples = 15

// WiFiService manages WiFi scanning and data aggregation
type WiFiService struct {
	scanner          WiFiBackend
	ctx              context.Context
	mu               sync.RWMutex
	scanning         bool
	cancelFunc       context.CancelFunc
	currentInterface string
	scanInFlight     atomic.Bool

	// Live config — read at the top of each scan iteration so SaveConfig()
	// changes (e.g. scan_interval) take effect on the next tick without
	// restarting the scan loop.
	config *liveConfig

	// latencySampler runs independently of the scan loop at a fixed 1 Hz so
	// RTT/jitter/loss measurements aren't throttled by scan_interval. Started
	// on first SetContext and stopped from Close.
	latencySampler *LatencySampler
	samplerOnce    sync.Once
	samplerCancel  context.CancelFunc

	// unifiPoller pulls device/client data from an optional UniFi controller
	// (see unifi_poller.go). Shares the sampler's lifecycle: started once from
	// SetContext, no-ops each tick until a controller URL + API key are set.
	unifiPoller *UniFiPoller

	// Aggregated data
	networks       []Network
	channelInfo    []ChannelInfo
	clientStats    ClientStats
	lastScanResult *ScanResult
	powerSurvey    *powerSurvey // AP power check; nil until first started

	// Signal history tracking
	signalHistory  []SignalDataPoint
	roamingHistory []RoamingEvent
	// Per-BSSID signal history for nearby APs. Filled on every scan tick
	// regardless of UI state so the Signal tab's "Other APs" chart survives
	// tab switches and short-term remounts. Entries unseen for
	// apHistoryRetention are garbage-collected to bound memory.
	apSignalHistory map[string]*apSignalEntry
	lastBSSID       string
	// lastBSSIDSeenAt is the wall-clock time of the last scan tick that
	// observed lastBSSID as the active (connected) BSSID. Used to estimate
	// RoamingEvent.DurationMs on the next BSSID transition. Stays frozen
	// across disconnects so a reconnect to a different BSSID naturally
	// reports duration-including-the-gap rather than duration-since-reconnect.
	lastBSSIDSeenAt time.Time
}

// NewWiFiService creates a new WiFi service
func NewWiFiService() *WiFiService {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		cacheDir = os.TempDir()
	}
	cacheFile := filepath.Join(cacheDir, "wifi-app", "oui.txt")

	if err := os.MkdirAll(filepath.Dir(cacheFile), 0755); err != nil {
		cacheFile = filepath.Join(os.TempDir(), "oui.txt")
	}

	// Load config eagerly so the first scan respects user settings. A failed
	// load (corrupted file, etc.) falls back to defaults inside LoadConfig.
	cfg, err := LoadConfig()
	if err != nil {
		slog.Warn("config load failed, using defaults", "err", err)
	}

	ws := &WiFiService{
		scanner:         NewWiFiScanner(cacheFile),
		config:          newLiveConfig(cfg),
		networks:        []Network{},
		channelInfo:     []ChannelInfo{},
		signalHistory:   []SignalDataPoint{},
		roamingHistory:  []RoamingEvent{},
		apSignalHistory: make(map[string]*apSignalEntry),
	}
	ws.latencySampler = NewLatencySampler(ws.config)
	ws.unifiPoller = NewUniFiPoller(ws.config)
	// Share the scanner's already-loaded OUI database with the UniFi poller so
	// client rosters can show device vendors. Optional: backends that don't
	// expose a lookup leave rosters vendor-less. Set before the loop starts.
	if vl, ok := ws.scanner.(interface{ LookupVendor(string) string }); ok {
		ws.unifiPoller.SetVendorLookup(vl.LookupVendor)
	}
	return ws
}

// GetConfig returns the current live config snapshot.
func (ws *WiFiService) GetConfig() Config {
	return ws.config.Get()
}

// UpdateConfig validates, persists, and applies a new config. The next scan
// loop iteration picks up the new values; ongoing work isn't interrupted.
// The UniFi poller is poked so freshly entered controller credentials take
// effect immediately instead of on its next scheduled tick.
func (ws *WiFiService) UpdateConfig(cfg Config) error {
	if err := SaveConfig(cfg); err != nil {
		return err
	}
	ws.config.Set(cfg)
	if ws.unifiPoller != nil {
		ws.unifiPoller.Poke()
	}
	return nil
}

// SetContext sets the Wails runtime context. First call boots the latency
// sampler — its lifecycle is tied to the Wails app context, not to the scan
// loop, so probes keep flowing even when the user pauses scanning.
func (ws *WiFiService) SetContext(ctx context.Context) {
	ws.ctx = ctx
	if ws.latencySampler != nil {
		ws.latencySampler.SetWailsContext(ctx)
	}
	if ws.unifiPoller != nil {
		ws.unifiPoller.SetWailsContext(ctx)
	}
	ws.samplerOnce.Do(func() {
		samplerCtx, cancel := context.WithCancel(ctx)
		ws.samplerCancel = cancel
		if ws.latencySampler != nil {
			ws.latencySampler.Start(samplerCtx)
		}
		if ws.unifiPoller != nil {
			ws.unifiPoller.Start(samplerCtx)
		}
	})
}

// StartScanning begins periodic WiFi scanning
func (ws *WiFiService) StartScanning(iface string) error {
	ws.mu.Lock()
	defer ws.mu.Unlock()

	if ws.scanning {
		return fmt.Errorf("scanning already in progress")
	}

	// Inherit from the Wails app context so app shutdown cancels scanning.
	// Fall back to Background when SetContext hasn't been called (tests).
	parent := ws.ctx
	if parent == nil {
		parent = context.Background()
	}
	scanCtx, cancel := context.WithCancel(parent)

	ws.currentInterface = iface
	ws.scanning = true
	ws.cancelFunc = cancel

	go ws.scanLoop(scanCtx, iface)

	return nil
}

// StopScanning stops the periodic scanning
func (ws *WiFiService) StopScanning() {
	ws.mu.Lock()
	if ws.cancelFunc != nil {
		ws.cancelFunc()
		ws.cancelFunc = nil
	}
	ws.scanning = false

	// Without scans a power check records nothing, so end the walk too.
	surveying := ws.powerSurvey != nil && ws.powerSurvey.running
	if surveying {
		ws.powerSurvey.running = false
	}
	powerSnapshot := ws.powerSurvey.status()
	ws.mu.Unlock()

	if surveying && ws.ctx != nil {
		runtime.EventsEmit(ws.ctx, "power:updated", powerSnapshot)
	}
}

// Close stops scanning and releases scanner resources.
func (ws *WiFiService) Close() error {
	ws.StopScanning()
	if ws.samplerCancel != nil {
		ws.samplerCancel()
	}
	if ws.latencySampler != nil {
		ws.latencySampler.Stop()
	}
	if ws.unifiPoller != nil {
		ws.unifiPoller.Stop()
	}
	if ws.scanner != nil {
		return ws.scanner.Close()
	}
	return nil
}

// GetLatencySummaries returns the current per-target latency snapshot. Used
// by the GetLatency binding so the frontend can populate the panel synchronously
// on tab switch without waiting for the next sampler tick.
func (ws *WiFiService) GetLatencySummaries() []LatencyTargetSummary {
	if ws.latencySampler == nil {
		return []LatencyTargetSummary{}
	}
	return ws.latencySampler.SnapshotSummaries()
}

// GetUniFiStatus returns the last UniFi controller snapshot. Used by the
// GetUniFiStatus binding so the frontend can hydrate synchronously; live
// updates arrive via the `unifi:updated` event.
func (ws *WiFiService) GetUniFiStatus() UniFiStatus {
	if ws.unifiPoller == nil {
		return UniFiStatus{}
	}
	return ws.unifiPoller.Snapshot()
}

// ResolveUniFiAPNames maps BSSIDs to UniFi controller device names (empty
// map when the integration is off or nothing matches). Used by the Roaming
// tab to label roam events with AP names instead of raw BSSIDs.
func (ws *WiFiService) ResolveUniFiAPNames(bssids []string) map[string]string {
	if ws.unifiPoller == nil {
		return map[string]string{}
	}
	return ws.unifiPoller.ResolveAPNames(bssids)
}

// scanLoop runs the periodic scanning loop
func (ws *WiFiService) scanLoop(ctx context.Context, iface string) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		start := time.Now()
		ws.performScan(ctx, iface)
		elapsed := time.Since(start)
		// Read the interval fresh each loop so a SaveConfig-driven change
		// (e.g. user drops scan_interval from 4 s to 1 s in the Settings
		// tab) takes effect on the next tick rather than requiring a scan
		// stop/start.
		sleepFor := ws.config.Get().ScanInterval() - elapsed
		if sleepFor < 0 {
			sleepFor = 0
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(sleepFor):
		}
	}
}

// performScan executes a single scan operation. ctx is propagated into
// scanWithBackoff so a pending retry-backoff doesn't block app shutdown.
func (ws *WiFiService) performScan(ctx context.Context, iface string) {
	if !ws.scanInFlight.CompareAndSwap(false, true) {
		return
	}
	defer ws.scanInFlight.Store(false)

	scanStart := time.Now()
	aps, err := ws.scanWithBackoff(ctx, iface)
	if b, ok := ws.scanner.(interface{ LastScanStart() time.Time }); ok {
		scanStart = b.LastScanStart()
	}
	if ctx.Err() != nil {
		// Scanning was stopped (or moved to another interface) while this scan
		// was in flight: don't publish its stale results or a bogus error.
		return
	}
	if err != nil {
		slog.Error("scan failed", "event", "scan_error", "interface", iface, "err", err)
		runtime.EventsEmit(ws.ctx, "scan:error", err.Error())
		return
	}
	for i := range aps {
		NormalizeAccessPoint(&aps[i])
	}

	// Join UniFi controller data (AP name/model/client count) onto the scan
	// results before aggregation copies APs into networks. In-memory only.
	if ws.unifiPoller != nil {
		ws.unifiPoller.EnrichAccessPoints(aps)
	}

	// Gather client-link data BEFORE taking the write lock: backends may
	// shell out (macOS wdutil/system_profiler can take seconds) and the
	// gateway lookup walks OS routing tables. Holding ws.mu through that
	// would stall every UI binding waiting on RLock.
	linkInfo, linkErr := ws.scanner.GetLinkInfo(iface)
	var stationStats map[string]string
	var stationErr error
	gateway, localIP := "", ""
	if linkErr == nil && linkInfo["connected"] == "true" {
		stationStats, stationErr = ws.scanner.GetStationStats(iface)
		gateway = defaultGatewayString()
		// Backends that identify interfaces by something the net package
		// can't resolve (Windows uses the adapter description) supply
		// local_ip themselves; otherwise resolve by interface name.
		if ip := linkInfo["local_ip"]; ip != "" {
			localIP = ip
		} else {
			localIP = ifaceIPv4(iface)
		}
	}

	// Aggregate data (read-only — no shared state touched)
	var connectedSSID, connectedBSSID string
	if linkErr == nil && linkInfo["connected"] == "true" {
		connectedSSID, connectedBSSID = linkInfo["ssid"], linkInfo["bssid"]
	}
	result := ws.aggregateData(aps, iface, connectedSSID, connectedBSSID)

	// Commit aggregated results + refresh client stats under a single write
	// lock, then snapshot what we're about to emit. The emits happen *after*
	// the lock is released so slow listeners can't block further scans.
	ws.mu.Lock()
	ws.lastScanResult = result
	ws.networks = result.Networks
	ws.channelInfo = result.Channels
	ws.recordAPSignalHistoryLocked(aps, result.Timestamp)
	surveying := ws.powerSurvey != nil && ws.powerSurvey.running
	if surveying && !scanStart.IsZero() { // cached results say nothing about this spot
		ws.powerSurvey.record(aps, scanStart)
	}
	roamingEvent := ws.updateClientStatsLocked(iface, linkInfo, linkErr, stationStats, stationErr, gateway, localIP)
	networksSnapshot := ws.networks
	channelsSnapshot := ws.channelInfo
	clientSnapshot := ws.cloneClientStatsLocked()
	if surveying && roamingEvent != nil {
		ws.powerSurvey.recordRoam(*roamingEvent)
	}
	powerSnapshot := ws.powerSurvey.status()
	ws.mu.Unlock()

	if roamingEvent != nil {
		runtime.EventsEmit(ws.ctx, "roaming:detected", *roamingEvent)
	}
	runtime.EventsEmit(ws.ctx, "networks:updated", networksSnapshot)
	runtime.EventsEmit(ws.ctx, "channels:updated", channelsSnapshot)
	runtime.EventsEmit(ws.ctx, "client:updated", clientSnapshot)
	if surveying {
		runtime.EventsEmit(ws.ctx, "power:updated", powerSnapshot)
	}
}

// scanWithBackoff retries a failing scan with short exponential backoff so a
// single transient driver hiccup doesn't surface as a scan:error toast.
// The backoff wait is ctx-aware so app shutdown doesn't have to wait for the
// full backoff window before the scan goroutine exits.
func (ws *WiFiService) scanWithBackoff(ctx context.Context, iface string) ([]AccessPoint, error) {
	var lastErr error
	for attempt := 0; attempt <= len(scanBackoffDelays); attempt++ {
		aps, err := ws.scanner.ScanNetworks(iface)
		if err == nil {
			return aps, nil
		}
		lastErr = err
		if attempt == len(scanBackoffDelays) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(scanBackoffDelays[attempt]):
		}
	}
	return nil, lastErr
}

// aggregateData aggregates access point data into networks and channel info.
// The connected SSID/BSSID (empty when disconnected) scope detectIssues.
func (ws *WiFiService) aggregateData(aps []AccessPoint, iface, connectedSSID, connectedBSSID string) *ScanResult {
	networkMap := make(map[string]*Network)
	channelMap := make(map[int]*ChannelInfo)

	for i := range aps {
		ap := aps[i]

		ap.WiFiGeneration = deriveWiFiGeneration(ap.Capabilities)
		ap.WiFiStandard = getDominantWiFiStandard(ap.Capabilities, ap.Band)
		ap.Beamforming = hasBeamformingSupport(ap.Capabilities, ap.MUMIMO)
		aps[i] = ap

		// Group by SSID. Hidden APs advertise an empty SSID; we key those
		// per-BSSID so two unrelated hidden networks don't collapse into one
		// row. The on-the-wire SSID stays empty so the UI can render "(hidden)".
		key := ap.SSID
		if key == "" {
			key = "<hidden:" + ap.BSSID + ">"
		}
		if _, exists := networkMap[key]; !exists {
			networkMap[key] = &Network{
				SSID:          ap.SSID,
				AccessPoints:  []AccessPoint{},
				BestSignal:    -100,
				Security:      ap.Security,
				Channel:       ap.Channel,
				IssueMessages: []string{},
			}
		}

		network := networkMap[key]
		network.AccessPoints = append(network.AccessPoints, ap)
		network.APCount = len(network.AccessPoints)

		if ap.Signal > network.BestSignal {
			network.BestSignal = ap.Signal
			network.BestSignalAP = ap.BSSID
			network.Channel = ap.Channel
		}

		// Group by channel
		if _, exists := channelMap[ap.Channel]; !exists {
			channelMap[ap.Channel] = &ChannelInfo{
				Channel:          ap.Channel,
				Frequency:        ap.Frequency,
				Band:             ap.Band,
				NetworkCount:     0,
				Networks:         []string{},
				Utilization:      0,
				CongestionLevel:  "low",
				OverlappingCount: 0,
			}
		}

		channel := channelMap[ap.Channel]
		channel.NetworkCount++
		channel.Networks = append(channel.Networks, ap.SSID)

		// Calculate utilization based on network count
		channel.Utilization = min(100, channel.NetworkCount*15)
		if channel.Utilization > 80 {
			channel.CongestionLevel = "high"
		} else if channel.Utilization > 50 {
			channel.CongestionLevel = "medium"
		}
	}

	// Convert maps to slices
	networks := make([]Network, 0, len(networkMap))
	for _, network := range networkMap {
		// Detect issues
		detectIssues(network, connectedSSID, connectedBSSID)
		networks = append(networks, *network)
	}

	// Sort networks by signal strength (descending)
	sort.Slice(networks, func(i, j int) bool {
		return networks[i].BestSignal > networks[j].BestSignal
	})

	channels := make([]ChannelInfo, 0, len(channelMap))
	for _, channel := range channelMap {
		// Calculate overlapping channels
		channel.OverlappingCount = ws.countOverlappingChannels(channel.Channel, channelMap)
		channels = append(channels, *channel)
	}

	// Sort channels by frequency
	sort.Slice(channels, func(i, j int) bool {
		return channels[i].Channel < channels[j].Channel
	})

	return &ScanResult{
		Timestamp:     time.Now(),
		Interface:     iface,
		Networks:      networks,
		Channels:      channels,
		TotalAPs:      len(aps),
		TotalNetworks: len(networks),
	}
}

// detectIssues checks for WiFi configuration issues
//
// Signal and channel checks only apply to networks the user is responsible for
// (the connected one, or any on a matched UniFi AP). A neighbour's distant AP
// being weak is expected, and flagging it buries the real findings.
func detectIssues(network *Network, connectedSSID, connectedBSSID string) {
	network.HasIssues = false
	network.IssueMessages = []string{}

	// Check for duplicate SSIDs with different security types
	securityTypes := make(map[string]bool)
	for _, ap := range network.AccessPoints {
		if ap.Security != "" {
			securityTypes[ap.Security] = true
		}
	}
	if len(securityTypes) > 1 {
		network.HasIssues = true
		network.IssueMessages = append(network.IssueMessages,
			"Multiple security types detected for same SSID")
	}

	relevant := connectedSSID != "" && network.SSID == connectedSSID
	for _, ap := range network.AccessPoints {
		if ap.UniFiDeviceID != "" || (connectedBSSID != "" && strings.EqualFold(ap.BSSID, connectedBSSID)) {
			relevant = true
		}
	}
	if !relevant {
		return
	}

	// Check for weak signal
	if network.BestSignal < -80 {
		network.HasIssues = true
		network.IssueMessages = append(network.IssueMessages,
			"Weak signal strength (below -80 dBm)")
	}

	// Check for channel overlap (2.4 GHz only). Go by band, not channel number:
	// 6 GHz reuses numbers 1-13. Check every AP, not just the strongest.
	for _, ap := range network.AccessPoints {
		if ap.Band != "2.4GHz" || ap.Channel <= 0 || ap.Channel == 1 || ap.Channel == 6 || ap.Channel == 11 {
			continue
		}
		network.HasIssues = true
		network.IssueMessages = appendUnique(network.IssueMessages,
			fmt.Sprintf("Channel %d may overlap with adjacent channels", ap.Channel))
	}
}

// countOverlappingChannels counts channels that overlap with the given channel
func (ws *WiFiService) countOverlappingChannels(channel int, channelMap map[int]*ChannelInfo) int {
	if channel > 14 {
		return 0 // 5 GHz channels don't overlap in the same way
	}

	count := 0
	for ch := range channelMap {
		if ch <= 14 && ch != channel {
			// 2.4 GHz channels overlap within 5 channel width
			if abs(ch-channel) <= 4 {
				count++
			}
		}
	}
	return count
}

// updateClientStatsLocked updates client connection statistics from
// pre-fetched backend data. The backend calls (GetLinkInfo/GetStationStats)
// and gateway/local-IP resolution happen in performScan BEFORE the lock is
// taken — they can block for seconds on some platforms and must not run
// under ws.mu. The caller MUST hold ws.mu.Lock for the duration of the call;
// the function reads and writes ws.clientStats, ws.signalHistory,
// ws.roamingHistory, and ws.lastBSSID without acquiring the mutex itself.
//
// Returns a non-nil RoamingEvent when this tick detected a BSSID transition;
// the caller emits it after releasing the lock.
func (ws *WiFiService) updateClientStatsLocked(iface string, linkInfo map[string]string, linkErr error, stationStats map[string]string, stationErr error, gateway, localIP string) *RoamingEvent {
	if linkErr != nil || linkInfo["connected"] == "false" {
		// Without a link the last AP's details would read as current.
		ws.clientStats = ClientStats{Interface: iface}
		return nil
	}

	if ws.clientStats.BSSID != linkInfo["bssid"] {
		// Some values below are only filled in when still unknown. They
		// belong to the previous AP, so start over.
		ws.clientStats = ClientStats{}
	}
	ws.clientStats.Connected = true
	ws.clientStats.Interface = iface
	ws.clientStats.SSID = linkInfo["ssid"]
	ws.clientStats.BSSID = linkInfo["bssid"]
	ws.clientStats.LocalIP = localIP
	ws.clientStats.Gateway = gateway

	if freq, err := strconv.ParseFloat(linkInfo["frequency"], 64); err == nil && freq != 0 {
		ws.clientStats.Frequency = freq
		ws.clientStats.Channel = frequencyToChannel(int(freq))
	}
	// Some backends (CoreWLAN) emit channel directly without a frequency
	// string; honour that and synthesise the frequency the other way round.
	if channel, err := strconv.Atoi(linkInfo["channel"]); err == nil && channel != 0 {
		if ws.clientStats.Channel == 0 {
			ws.clientStats.Channel = channel
		}
		if ws.clientStats.Frequency == 0 {
			ws.clientStats.Frequency = float64(channelToFrequency(channel))
		}
	}
	if width, err := strconv.Atoi(linkInfo["channel_width"]); err == nil && width != 0 {
		ws.clientStats.ChannelWidth = width
	}
	if noise, err := strconv.Atoi(linkInfo["noise"]); err == nil && noise != 0 {
		ws.clientStats.Noise = noise
	}

	if signal, err := strconv.Atoi(linkInfo["signal"]); err == nil {
		ws.clientStats.Signal = signal
	}

	if stationErr == nil && stationStats != nil {
		if signalAvg, err := strconv.Atoi(stationStats["signal_avg"]); err == nil {
			ws.clientStats.SignalAvg = signalAvg
		} else {
			ws.clientStats.SignalAvg = ws.clientStats.Signal
		}

		if txBitrate, err := strconv.ParseFloat(stationStats["tx_bitrate"], 64); err == nil {
			ws.clientStats.TxBitrate = txBitrate
		}
		if rxBitrate, err := strconv.ParseFloat(stationStats["rx_bitrate"], 64); err == nil {
			ws.clientStats.RxBitrate = rxBitrate
		}

		if wifiStd := stationStats["wifi_standard"]; wifiStd != "" {
			ws.clientStats.WiFiStandard = wifiStd
		}
		// Always run parseBitrateInfo when we have a bitrate string: it's the
		// only source of MIMOConfig (and ChannelWidth on backends that don't
		// emit it directly). Don't let an explicit wifi_standard skip it.
		if txBitrateInfo := stationStats["tx_bitrate_info"]; txBitrateInfo != "" {
			parsedStd, parsedWidth, parsedMimo := parseBitrateInfo(txBitrateInfo)
			// The rate describes the latest frame. Right after joining that can
			// be a slow legacy one (or nothing yet), so let later frames
			// improve on it, but don't let a legacy one undo that.
			std := ws.clientStats.WiFiStandard
			if std == "" || std == "Unknown" || strings.HasPrefix(std, "Legacy") {
				ws.clientStats.WiFiStandard = parsedStd
			}
			if linkInfo["channel_width"] == "" && stationStats["channel_width"] == "" {
				// Legacy frames are always 20 MHz and say nothing about the link.
				// Others are followed both ways: APs do change width.
				if ws.clientStats.ChannelWidth == 0 || !strings.HasPrefix(parsedStd, "Legacy") {
					ws.clientStats.ChannelWidth, _ = strconv.Atoi(parsedWidth)
				}
			}
			if parsedMimo != "" && parsedMimo != "1x1" {
				ws.clientStats.MIMOConfig = parsedMimo
			} else if ws.clientStats.MIMOConfig == "" {
				ws.clientStats.MIMOConfig = parsedMimo
			}
		}
		if width, err := strconv.Atoi(stationStats["channel_width"]); err == nil && width != 0 && ws.clientStats.ChannelWidth == 0 {
			ws.clientStats.ChannelWidth = width
		}
		if noise, err := strconv.Atoi(stationStats["noise"]); err == nil && noise != 0 {
			ws.clientStats.Noise = noise
		}
		if snr, err := strconv.Atoi(stationStats["snr"]); err == nil && snr != 0 {
			ws.clientStats.SNR = snr
		}

		if txBytes, err := strconv.ParseUint(stationStats["tx_bytes"], 10, 64); err == nil {
			ws.clientStats.TxBytes = txBytes
		}
		if rxBytes, err := strconv.ParseUint(stationStats["rx_bytes"], 10, 64); err == nil {
			ws.clientStats.RxBytes = rxBytes
		}
		if txPackets, err := strconv.ParseUint(stationStats["tx_packets"], 10, 64); err == nil {
			ws.clientStats.TxPackets = txPackets
		}
		if rxPackets, err := strconv.ParseUint(stationStats["rx_packets"], 10, 64); err == nil {
			ws.clientStats.RxPackets = rxPackets
		}

		if txRetries, err := strconv.ParseUint(stationStats["tx_retries"], 10, 64); err == nil {
			ws.clientStats.TxRetries = &txRetries
		}
		if txFailed, err := strconv.ParseUint(stationStats["tx_failed"], 10, 64); err == nil {
			ws.clientStats.TxFailed = &txFailed
		}

		if ws.clientStats.TxRetries != nil && ws.clientStats.TxPackets > 0 {
			rate := float64(*ws.clientStats.TxRetries) / float64(ws.clientStats.TxPackets) * 100
			ws.clientStats.RetryRate = &rate
		}

		if connectedTime, err := strconv.Atoi(stationStats["connected_time"]); err == nil {
			ws.clientStats.ConnectedTime = connectedTime
		}

		if lastAckSignal, err := strconv.Atoi(stationStats["last_ack_signal"]); err == nil {
			ws.clientStats.LastAckSignal = lastAckSignal
		}
	}

	roamingEvent := ws.updateSignalHistoryLocked()
	NormalizeClientStats(&ws.clientStats)
	return roamingEvent
}

// updateSignalHistoryLocked appends the current signal reading and detects
// roaming events. Caller must hold ws.mu.Lock. Returns the detected roaming
// event (nil when no BSSID transition happened); the caller is responsible
// for emitting it after the lock is released — EventsEmit must not run under
// ws.mu.
//
// This function only runs on scan ticks where the client is connected —
// updateClientStatsLocked early-returns on a disconnected interface. That
// means ws.lastBSSIDSeenAt stays frozen across disconnect gaps, so the
// DurationMs computation below naturally covers "old BSSID last observed"
// through "new BSSID first observed", including any mid-roam outage.
//
// Duration resolution is capped by the scan interval. With the default 4 s
// cadence a 200 ms real roam and a 1500 ms real roam will both report
// somewhere in the 0–4000 ms range depending on tick phase. Tighten
// `scan_interval_seconds` in config for finer granularity.
func (ws *WiFiService) updateSignalHistoryLocked() *RoamingEvent {
	now := time.Now()
	dataPoint := SignalDataPoint{
		Timestamp: now,
		Signal:    ws.clientStats.Signal,
		BSSID:     ws.clientStats.BSSID,
	}

	// appendCapped allocates a fresh backing array when truncating, so prior
	// slice headers handed out via GetClientStats remain valid and immutable.
	cfg := ws.config.Get()
	ws.signalHistory = appendCapped(ws.signalHistory, dataPoint, cfg.SignalHistorySize())

	// Detect roaming events
	var detected *RoamingEvent
	if ws.lastBSSID != "" && ws.lastBSSID != ws.clientStats.BSSID {
		// Find previous signal
		var prevSignal int
		for i := len(ws.signalHistory) - 2; i >= 0; i-- {
			if ws.signalHistory[i].BSSID == ws.lastBSSID {
				prevSignal = ws.signalHistory[i].Signal
				break
			}
		}

		var durationMs int64
		if !ws.lastBSSIDSeenAt.IsZero() {
			durationMs = now.Sub(ws.lastBSSIDSeenAt).Milliseconds()
		}

		roamingEvent := RoamingEvent{
			Timestamp:      now,
			PreviousBSSID:  ws.lastBSSID,
			NewBSSID:       ws.clientStats.BSSID,
			PreviousSignal: prevSignal,
			NewSignal:      ws.clientStats.Signal,
			DurationMs:     durationMs,
		}
		ws.roamingHistory = appendCapped(ws.roamingHistory, roamingEvent, cfg.RoamingHistorySize)
		detected = &roamingEvent
	}

	ws.lastBSSID = ws.clientStats.BSSID
	ws.lastBSSIDSeenAt = now
	// Note: SignalHistory/RoamingHistory on ClientStats are populated lazily
	// via cloneClientStatsLocked when a caller asks for a snapshot; we never
	// hand out the live backing slices anymore.
	return detected
}

// recordAPSignalHistoryLocked appends one signal sample per observed BSSID
// from this scan tick, trims each per-BSSID series to the configured cap,
// and drops entries unseen for apHistoryRetention. Caller must hold
// ws.mu.Lock.
func (ws *WiFiService) recordAPSignalHistoryLocked(aps []AccessPoint, ts time.Time) {
	if ws.apSignalHistory == nil {
		ws.apSignalHistory = make(map[string]*apSignalEntry)
	}
	cap := ws.config.Get().SignalHistorySize()
	if cap > apHistoryMaxPerAP {
		cap = apHistoryMaxPerAP
	}
	if cap < 1 {
		cap = 1
	}
	for _, ap := range aps {
		if ap.BSSID == "" {
			continue
		}
		entry, ok := ws.apSignalHistory[ap.BSSID]
		if !ok {
			entry = &apSignalEntry{}
			ws.apSignalHistory[ap.BSSID] = entry
		}
		if ap.SSID != "" {
			entry.ssid = ap.SSID
		}
		entry.lastSeen = ts
		if ap.BSSLoadUtilization != nil {
			entry.busy = appendCapped(entry.busy, *ap.BSSLoadUtilization, busyAdviceSamples)
		}
		entry.points = appendCapped(entry.points, SignalDataPoint{
			Timestamp: ts,
			Signal:    ap.Signal,
			BSSID:     ap.BSSID,
		}, cap)
	}
	cutoff := ts.Add(-apHistoryRetention)
	for bssid, entry := range ws.apSignalHistory {
		if entry.lastSeen.Before(cutoff) {
			delete(ws.apSignalHistory, bssid)
		}
	}
}

// GetAPSignalHistories returns a snapshot of every tracked BSSID's signal
// history. Each returned APSignalHistory owns a fresh Points slice; the
// caller may mutate it without affecting the live store.
func (ws *WiFiService) GetAPSignalHistories() []APSignalHistory {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	out := make([]APSignalHistory, 0, len(ws.apSignalHistory))
	for bssid, entry := range ws.apSignalHistory {
		if entry == nil || len(entry.points) == 0 {
			continue
		}
		pts := make([]SignalDataPoint, len(entry.points))
		copy(pts, entry.points)
		out = append(out, APSignalHistory{
			BSSID:  bssid,
			SSID:   entry.ssid,
			Points: pts,
		})
	}
	return out
}

// cloneClientStatsLocked returns a deep copy of ws.clientStats with fresh
// SignalHistory/RoamingHistory slices. Caller must hold the lock.
func (ws *WiFiService) cloneClientStatsLocked() ClientStats {
	out := ws.clientStats
	if n := len(ws.signalHistory); n > 0 {
		out.SignalHistory = make([]SignalDataPoint, n)
		copy(out.SignalHistory, ws.signalHistory)
	} else {
		out.SignalHistory = nil
	}
	if n := len(ws.roamingHistory); n > 0 {
		out.RoamingHistory = make([]RoamingEvent, n)
		copy(out.RoamingHistory, ws.roamingHistory)
	} else {
		out.RoamingHistory = nil
	}
	return out
}

// GetNetworks returns the list of discovered WiFi networks
func (ws *WiFiService) GetNetworks() []Network {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	return ws.networks
}

// GetClientStats returns a snapshot of current client connection statistics.
// The returned value owns its SignalHistory/RoamingHistory slices — callers
// may inspect or mutate them without affecting the service's live state.
func (ws *WiFiService) GetClientStats() ClientStats {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	return ws.cloneClientStatsLocked()
}

// GetChannelAnalysis returns channel utilization information
func (ws *WiFiService) GetChannelAnalysis() []ChannelInfo {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	return ws.channelInfo
}

// IsScanning returns whether scanning is currently active
func (ws *WiFiService) IsScanning() bool {
	ws.mu.RLock()
	defer ws.mu.RUnlock()
	return ws.scanning
}

const stickyClientAdvice = "Your device appears to be a 'sticky client' - it's staying connected to a weak AP when better options are available. Consider enabling 802.11k/v/r on your network or adjusting client roaming settings."

// isStickyClientLocked reports whether we are currently on a weak AP while a
// much stronger one serves the same SSID. Caller holds ws.mu.
func (ws *WiFiService) isStickyClientLocked() bool {
	if !ws.clientStats.Connected || ws.clientStats.SSID == "" || ws.clientStats.Signal >= -75 {
		return false
	}
	for _, network := range ws.networks {
		if network.SSID != ws.clientStats.SSID {
			continue
		}
		for _, ap := range network.AccessPoints {
			if !strings.EqualFold(ap.BSSID, ws.clientStats.BSSID) && ap.Signal > ws.clientStats.Signal+10 {
				return true
			}
		}
	}
	return false
}

// AnalyzeRoamingQuality analyzes roaming quality based on signal history.
func (ws *WiFiService) AnalyzeRoamingQuality() RoamingQualityReport {
	ws.mu.RLock()
	defer ws.mu.RUnlock()

	// Checked before the no-history return: a client that never roams is the
	// typical sticky client.
	stickyClient := ws.isStickyClientLocked()

	// Durations are measured from one scan to the next, so even an instant
	// roam shows up as one scan interval.
	slowRoamMs := (ws.config.Get().ScanInterval() + 2*time.Second).Milliseconds()

	if len(ws.roamingHistory) == 0 {
		if stickyClient {
			return RoamingQualityReport{StickyClient: true, RoamingAdvice: stickyClientAdvice, SlowRoamThresholdMs: slowRoamMs}
		}
		return RoamingQualityReport{
			SlowRoamThresholdMs: slowRoamMs,
			RoamingAdvice:       "Walk from one access point to another with this device to see how it roams.",
		}
	}

	totalRoams := len(ws.roamingHistory)
	goodRoams := 0
	badRoams := 0
	totalSignalChange := 0

	// Duration aggregates. We skip DurationMs==0 entries when computing the
	// average so a single "unbounded" first roam doesn't pull the mean down.
	// Max is similarly skipped. SlowRoamCount counts roams that surely took
	// 2 s or more: the "auth issues" tier, not just "a bit slower than 802.11r
	// would manage".
	var totalDurationMs int64
	var maxDurationMs int64
	durationSamples := 0
	slowRoamCount := 0

	for _, event := range ws.roamingHistory {
		signalChange := event.NewSignal - event.PreviousSignal
		totalSignalChange += signalChange
		if signalChange >= 0 {
			goodRoams++
		} else {
			badRoams++
		}
		if event.DurationMs > 0 {
			totalDurationMs += event.DurationMs
			durationSamples++
			if event.DurationMs > maxDurationMs {
				maxDurationMs = event.DurationMs
			}
			if event.DurationMs >= slowRoamMs {
				slowRoamCount++
			}
		}
	}

	avgSignalChange := 0
	if totalRoams > 0 {
		avgSignalChange = totalSignalChange / totalRoams
	}

	var avgDurationMs int64
	if durationSamples > 0 {
		avgDurationMs = totalDurationMs / int64(durationSamples)
	}

	excessiveRoaming := totalRoams > 10 && len(ws.signalHistory) > 0 &&
		float64(totalRoams)/float64(len(ws.signalHistory))*100 > 5

	var timeSinceLastRoam string
	lastRoam := ws.roamingHistory[len(ws.roamingHistory)-1]
	timeSince := time.Since(lastRoam.Timestamp)
	switch {
	case timeSince < time.Minute:
		timeSinceLastRoam = fmt.Sprintf("%ds ago", int(timeSince.Seconds()))
	case timeSince < time.Hour:
		timeSinceLastRoam = fmt.Sprintf("%dm ago", int(timeSince.Minutes()))
	default:
		timeSinceLastRoam = fmt.Sprintf("%dh %dm ago", int(timeSince.Hours()), int(timeSince.Minutes())%60)
	}

	var advice string
	switch {
	case slowRoamCount > 0 && slowRoamCount*2 >= durationSamples && durationSamples > 0:
		// Majority of roams over the 2 s "auth issues" threshold — promote
		// this over the generic excessive/sticky messaging because a slow
		// roam is the diagnostic pattern that points at 802.1X / radius /
		// AKM-mismatch problems the tech can actually fix.
		advice = "Multiple roams exceeded 2 s. Common causes: 802.1X / RADIUS latency, missing 802.11r/k/v support, or AKM mismatches between APs. Check the authentication path first."
	case excessiveRoaming:
		advice = "Your device is roaming excessively. This may indicate overlapping AP coverage or unstable connections. Consider adjusting AP placement or roaming aggressiveness settings."
	case stickyClient:
		advice = stickyClientAdvice
	case avgSignalChange > 5:
		advice = "Roaming is working well! Your device is successfully moving to stronger access points."
	case avgSignalChange < -5:
		advice = "Roaming decisions may not be optimal. Your device sometimes roams to weaker APs. This could indicate AP coverage overlap issues."
	default:
		advice = "Roaming behavior appears normal. Signal quality is maintained during transitions."
	}

	return RoamingQualityReport{
		TotalRoams:        totalRoams,
		GoodRoams:         goodRoams,
		BadRoams:          badRoams,
		AvgSignalChange:   avgSignalChange,
		ExcessiveRoaming:  excessiveRoaming,
		StickyClient:      stickyClient,
		TimeSinceLastRoam: timeSinceLastRoam,
		RoamingAdvice:     advice,
		AvgRoamDurationMs: avgDurationMs,
		MaxRoamDurationMs: maxDurationMs,
		SlowRoamCount:     slowRoamCount,

		SlowRoamThresholdMs: slowRoamMs,
	}
}

// GetAPPlacementRecommendations provides recommendations for the connected
// network. Neighbours' networks are not the user's to fix.
func (ws *WiFiService) GetAPPlacementRecommendations() []string {
	ws.mu.RLock()
	defer ws.mu.RUnlock()

	recommendations := []string{}
	if !ws.clientStats.Connected || ws.clientStats.SSID == "" {
		return recommendations
	}
	for _, network := range ws.networks {
		if network.SSID != ws.clientStats.SSID {
			continue
		}
		if network.BestSignal < -70 {
			recommendations = append(recommendations,
				fmt.Sprintf("'%s' is weak here (%d dBm). If this spot needs WiFi, move an access point closer or add one",
					network.SSID, network.BestSignal))
		}
		flagged := map[int]bool{}
		for _, ap := range network.AccessPoints {
			if ap.Band == "2.4GHz" && ap.Channel != 1 && ap.Channel != 6 && ap.Channel != 11 && !flagged[ap.Channel] {
				flagged[ap.Channel] = true
				recommendations = append(recommendations,
					fmt.Sprintf("'%s' uses 2.4 GHz channel %d, which overlaps its neighbours. Use 1, 6 or 11", network.SSID, ap.Channel))
			}
			if entry := ws.apSignalHistory[ap.BSSID]; entry != nil && len(entry.busy) >= busyAdviceSamples {
				sum := 0
				for _, b := range entry.busy {
					sum += b
				}
				if avg := sum / len(entry.busy); avg >= 60 {
					recommendations = append(recommendations,
						fmt.Sprintf("Channel %d has been %d%% busy on average over the last %d scans, according to the access point %s. Consider a quieter channel",
							ap.Channel, avg, len(entry.busy), ap.BSSID))
				}
			}
		}
	}
	return recommendations
}

// Helper functions

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// ifaceIPv4 returns the first non-loopback IPv4 address bound to the named
// interface, or "" if the interface is missing or has no IPv4 lease yet.
func ifaceIPv4(name string) string {
	if name == "" {
		return ""
	}
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP == nil {
			continue
		}
		ip := ipnet.IP.To4()
		if ip == nil || ip.IsLoopback() {
			continue
		}
		return ip.String()
	}
	return ""
}

// defaultGatewayString wraps defaultGateway() to return a string suitable for
// the JSON payload, swallowing errors (e.g. no default route on a freshly
// associated interface still negotiating DHCP).
func defaultGatewayString() string {
	ip, err := defaultGateway()
	if err != nil || ip == nil {
		return ""
	}
	return ip.String()
}
