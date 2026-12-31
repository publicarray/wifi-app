package main

// UniFiPoller periodically pulls devices + connected clients from a UniFi
// Network controller (see unifi_client.go) and publishes a UniFiStatus
// snapshot over the `unifi:updated` Wails event. It also serves as the join
// point for scan enrichment: EnrichAccessPoints matches scanned BSSIDs to
// controller devices so AP rows can show the controller-assigned name/model.
//
// Lifecycle mirrors LatencySampler: bound to the shared liveConfig, started
// once from WiFiService.SetContext, config re-read every tick so Settings
// changes apply without a restart, and all Wails emits happen off-lock.

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// uniFiPollInterval is the controller poll cadence. Controller data changes
// slowly (device names, client counts), so 30 s keeps load negligible;
// SaveConfig pokes the loop for an immediate re-poll when settings change.
const uniFiPollInterval = 30 * time.Second

// uniFiTickBudget bounds the essential requests (sites + devices + clients).
const uniFiTickBudget = 25 * time.Second

// uniFiDetailBudget separately bounds the optional requests that follow
// (per-device diagnostics, WLANs, version).
const uniFiDetailBudget = 15 * time.Second

type UniFiPoller struct {
	mu sync.RWMutex

	cfg       *liveConfig
	wailsCtx  context.Context
	eventName string

	running    bool
	cancelLoop context.CancelFunc
	cancelTick context.CancelFunc // aborts the poll round in progress
	poke       chan struct{}

	client     *uniFiClient
	clientKey  string // url\x00key\x00insecure\x00site — client is rebuilt when it changes
	appVersion string // cached /info result per client

	// vendorFn resolves a MAC to a vendor name for client-roster enrichment.
	// Injected once at construction (before the loop starts) from the scanner's
	// OUI database; nil on platforms/backends that don't expose one.
	vendorFn func(string) string

	status      UniFiStatus
	devices     []UniFiDeviceInfo // MACs normalized; matching source for enrichment
	hiddenWLANs []uniFiWLAN       // enabled hidden WLANs, when they share one name
}

// uniFiRosterCap bounds the per-device client roster carried in events so a
// dense site can't bloat every unifi:updated payload.
const uniFiRosterCap = 50

func NewUniFiPoller(cfg *liveConfig) *UniFiPoller {
	return &UniFiPoller{
		cfg:       cfg,
		eventName: "unifi:updated",
		poke:      make(chan struct{}, 1),
	}
}

// SetVendorLookup injects the OUI vendor resolver. Call before Start; it is
// read from the poll goroutine without locking on that assumption.
func (p *UniFiPoller) SetVendorLookup(fn func(string) string) {
	p.vendorFn = fn
}

// SetWailsContext attaches the Wails runtime context used for EventsEmit.
func (p *UniFiPoller) SetWailsContext(ctx context.Context) {
	p.mu.Lock()
	p.wailsCtx = ctx
	p.mu.Unlock()
}

// Start boots the poll loop. Idempotent while running.
func (p *UniFiPoller) Start(parent context.Context) {
	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	p.running = true
	p.cancelLoop = cancel
	p.mu.Unlock()

	go p.loop(ctx)
}

// Stop cancels the poll loop.
func (p *UniFiPoller) Stop() {
	p.mu.Lock()
	cancel := p.cancelLoop
	p.cancelLoop = nil
	p.running = false
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Poke asks the loop to re-poll now — called after SaveConfig so a freshly
// entered URL/API key takes effect immediately instead of after the next
// 30 s tick. A round already in progress is abandoned, since it may be using
// the old settings. Non-blocking; coalesces bursts.
func (p *UniFiPoller) Poke() {
	select {
	case p.poke <- struct{}{}:
	default:
	}
	p.mu.RLock()
	cancel := p.cancelTick
	p.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
}

func (p *UniFiPoller) loop(ctx context.Context) {
	ticker := time.NewTicker(uniFiPollInterval)
	defer ticker.Stop()

	p.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.tick(ctx)
		case <-p.poke:
			p.tick(ctx)
		}
	}
}

func (p *UniFiPoller) tick(parent context.Context) {
	// Registered before the config is read, so a Poke for a newer config
	// either cancels this round or happened early enough for us to see it.
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	p.mu.Lock()
	p.cancelTick = cancel
	p.mu.Unlock()

	cfg := p.cfg.Get()

	if cfg.UniFiControllerURL == "" || cfg.UniFiAPIKey == "" {
		p.mu.Lock()
		p.client = nil // re-enabling starts from a fresh "waiting" status
		p.mu.Unlock()
		p.publish(UniFiStatus{Configured: false}, nil)
		return
	}

	client, fresh := p.ensureClient(cfg)

	status := UniFiStatus{
		Configured:    true,
		ControllerURL: cfg.UniFiControllerURL,
	}
	if fresh {
		// Drop any previous controller's data and show "waiting for first
		// poll" instead of "not configured" while the requests run.
		p.setHiddenWLANs(nil)
		p.publish(status, nil)
	}
	status.LastUpdated = time.Now()

	infos, ok := p.pollBasics(ctx, client, cfg, &status)
	if ctx.Err() != nil {
		return // superseded by Poke, or shutting down
	}
	if !ok {
		p.publish(status, nil)
		return
	}

	// Publish names/states/counts right away; the optional diagnostics below
	// can be slow. Until they arrive, show the previous round's diagnostics.
	p.mu.RLock()
	prev := p.devices
	status.ApplicationVersion = p.appVersion
	p.mu.RUnlock()
	status.Connected = true
	status.Devices = withPreviousDetails(infos, prev)
	p.publish(status, status.Devices)

	detailCtx, cancelDetail := context.WithTimeout(ctx, uniFiDetailBudget)
	defer cancelDetail()

	var (
		wg      sync.WaitGroup
		version string
		hidden  []uniFiWLAN
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		version = p.cachedAppVersion(detailCtx, client)
	}()
	go func() {
		defer wg.Done()
		// WLANs only feed hidden-SSID naming; many controller versions don't
		// expose them and that's fine.
		wlans, err := client.WLANs(detailCtx, status.SiteID)
		if err != nil {
			slog.Debug("unifi wlan list failed", "event", "unifi_wlans", "err", err)
			return
		}
		hidden = pickHiddenWLANs(wlans)
	}()
	timedOut := enrichDeviceDetails(detailCtx, client, status.SiteID, infos)
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	resolveUplinks(infos)

	if timedOut && status.Error == "" {
		status.Error = "device diagnostics timed out — some health data is missing"
	}
	status.ApplicationVersion = version
	status.Devices = infos
	p.setHiddenWLANs(hidden)
	p.publish(status, infos)
}

// pollBasics fetches sites, devices and clients, filling status and returning
// the sorted device list. ok is false when no device list could be obtained
// (status.Error then says why).
func (p *UniFiPoller) pollBasics(parent context.Context, client *uniFiClient, cfg Config, status *UniFiStatus) (infos []UniFiDeviceInfo, ok bool) {
	ctx, cancel := context.WithTimeout(parent, uniFiTickBudget)
	defer cancel()

	fail := func(stage, prefix string, err error) {
		if parent.Err() != nil {
			return // cancelled on purpose; nothing went wrong
		}
		status.Error = prefix + err.Error()
		slog.Warn("unifi poll failed", "event", "unifi_error", "stage", stage, "err", err)
	}

	sites, err := client.Sites(ctx)
	if err != nil {
		fail("sites", "", err)
		return nil, false
	}
	site, found := pickUniFiSite(sites, cfg.UniFiSite)
	if !found {
		status.Error = "controller returned no matching site"
		return nil, false
	}
	status.SiteID = site.ID
	status.SiteName = site.Name

	devices, err := client.Devices(ctx, site.ID)
	if err != nil {
		fail("devices", "", err)
		return nil, false
	}

	// Clients are best-effort: a failure here still leaves the device list
	// usable, with client counts unknown (nil) rather than zero.
	rosterByDevice := map[string][]UniFiClientInfo{}
	clients, err := client.Clients(ctx, site.ID)
	clientsKnown := err == nil
	if err != nil {
		fail("clients", "client list unavailable: ", err)
	} else {
		wireless, wired := 0, 0
		for _, c := range clients {
			switch strings.ToUpper(c.Type) {
			case "WIRELESS":
				wireless++
				if c.UplinkDeviceID != "" {
					mac := normalizeMAC(c.MACAddress)
					vendor := ""
					if p.vendorFn != nil {
						vendor = p.vendorFn(mac)
					}
					rosterByDevice[c.UplinkDeviceID] = append(rosterByDevice[c.UplinkDeviceID], UniFiClientInfo{
						Name:        c.Name,
						MAC:         mac,
						IP:          c.IPAddress,
						Vendor:      vendor,
						Guest:       strings.EqualFold(c.Access.Type, "GUEST"),
						Randomized:  isRandomizedMAC(mac),
						ConnectedAt: c.ConnectedAt,
					})
				}
			case "WIRED":
				wired++
			}
		}
		status.WirelessClients = intPtr(wireless)
		status.WiredClients = intPtr(wired)
	}

	infos = make([]UniFiDeviceInfo, 0, len(devices))
	for _, d := range devices {
		roster := rosterByDevice[d.ID]
		sort.Slice(roster, func(i, j int) bool {
			if roster[i].Name != roster[j].Name {
				return roster[i].Name < roster[j].Name
			}
			return roster[i].MAC < roster[j].MAC
		})
		var count *int
		if clientsKnown {
			count = intPtr(len(roster))
		}
		if len(roster) > uniFiRosterCap {
			roster = roster[:uniFiRosterCap]
		}
		infos = append(infos, UniFiDeviceInfo{
			ID:                d.ID,
			Name:              d.Name,
			Model:             d.Model,
			MAC:               normalizeMAC(d.MACAddress),
			IP:                d.IPAddress,
			State:             d.State,
			FirmwareVersion:   d.FirmwareVersion,
			FirmwareUpdatable: d.FirmwareUpdatable,
			IsAccessPoint:     hasFeature(d.Features, "accessPoint"),
			ClientCount:       count,
			Clients:           roster,
		})
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos, true
}

// withPreviousDetails returns a copy of infos carrying the diagnostics from
// the previous round, so they don't blink out while fresh ones are fetched.
// infos itself is left untouched: it goes on to be enriched while the copy is
// already visible to readers.
func withPreviousDetails(infos, prev []UniFiDeviceInfo) []UniFiDeviceInfo {
	byID := make(map[string]*UniFiDeviceInfo, len(prev))
	for i := range prev {
		byID[prev[i].ID] = &prev[i]
	}
	out := make([]UniFiDeviceInfo, len(infos))
	copy(out, infos)
	for i := range out {
		old, ok := byID[out[i].ID]
		if !ok {
			continue
		}
		out[i].UplinkDeviceID = old.UplinkDeviceID
		out[i].UplinkName = old.UplinkName
		out[i].UplinkPortSpeedMbps = old.UplinkPortSpeedMbps
		out[i].UptimeSec = old.UptimeSec
		out[i].CPUPct = old.CPUPct
		out[i].MemPct = old.MemPct
		out[i].LoadAvg1 = old.LoadAvg1
		out[i].UplinkTxBps = old.UplinkTxBps
		out[i].UplinkRxBps = old.UplinkRxBps
		out[i].Radios = old.Radios
	}
	return out
}

// pickHiddenWLANs returns the enabled hidden WLANs when they all share one
// name. With several differently named hidden WLANs there is no safe way to
// label a specific hidden BSSID, so nil (don't label) is returned instead of
// guessing.
func pickHiddenWLANs(wlans []uniFiWLAN) []uniFiWLAN {
	var out []uniFiWLAN
	for _, w := range wlans {
		hidden, _ := w.hiddenFlag()
		if !w.isEnabled() || !hidden || w.displayName() == "" {
			continue
		}
		if len(out) > 0 && out[0].displayName() != w.displayName() {
			return nil
		}
		out = append(out, w)
	}
	return out
}

// wlanCouldBe reports whether a hidden BSSID on the given device is consistent
// with the WLAN's configured bands, AP assignment and security.
func wlanCouldBe(w uniFiWLAN, deviceID string, ap *AccessPoint) bool {
	if len(w.FrequenciesGHz) > 0 {
		match := false
		for _, f := range w.FrequenciesGHz {
			if ap.Band == strconv.FormatFloat(f, 'f', -1, 64)+"GHz" {
				match = true
			}
		}
		if !match {
			return false
		}
	}
	if w.DeviceFilter != nil {
		// Tag-based assignment isn't resolved to devices, so it can't be
		// confirmed; DeviceIDs is empty then and nothing matches.
		match := false
		for _, id := range w.DeviceFilter.DeviceIDs {
			if id == deviceID {
				match = true
			}
		}
		if !match {
			return false
		}
	}
	sec := strings.ToUpper(ap.Security)
	switch cfg := strings.ToUpper(w.Security.Type); {
	case sec == "" || cfg == "":
		return true
	case cfg == "OPEN":
		return sec == "OPEN" || strings.Contains(sec, "OWE")
	case strings.HasPrefix(cfg, "WPA2_WPA3"):
		return strings.HasPrefix(sec, "WPA2") || strings.HasPrefix(sec, "WPA3")
	case strings.HasPrefix(cfg, "WPA2"):
		return strings.HasPrefix(sec, "WPA2")
	case strings.HasPrefix(cfg, "WPA3"):
		return strings.HasPrefix(sec, "WPA3")
	}
	return true
}

// uniFiDeepPollConcurrency bounds how many device detail/stats requests run
// at once so a dense site doesn't open dozens of parallel connections.
const uniFiDeepPollConcurrency = 6

// hasFeature reports whether a device's feature list contains name.
func hasFeature(features []string, name string) bool {
	for _, f := range features {
		if strings.EqualFold(f, name) {
			return true
		}
	}
	return false
}

// enrichDeviceDetails fills uplink/radio/health fields on infos by fetching the
// per-device detail + latest-statistics endpoints concurrently. Best-effort:
// any per-device error leaves that device's extended fields at their zero
// value. Each goroutine writes only its own slice index, so no lock is needed
// and the slice must not be reordered while this runs. Reports whether any
// request timed out (as opposed to the endpoint not being available).
func enrichDeviceDetails(ctx context.Context, client *uniFiClient, siteID string, infos []UniFiDeviceInfo) bool {
	var timedOut atomic.Bool
	sem := make(chan struct{}, uniFiDeepPollConcurrency)
	var wg sync.WaitGroup
	for i := range infos {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			if mergeDeviceDetail(ctx, client, siteID, &infos[i]) {
				timedOut.Store(true)
			}
		}(i)
	}
	wg.Wait()
	return timedOut.Load()
}

// isUniFiTimeout matches wrapped context deadlines and http.Client timeouts.
func isUniFiTimeout(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}

// uplinkPortSpeed returns the speed of the uplink port when it can be
// identified: the API doesn't say which port is the uplink, so that is only
// when exactly one port is up. Otherwise 0.
func uplinkPortSpeed(ports []uniFiPort) int {
	up, speed := 0, 0
	for _, p := range ports {
		if strings.EqualFold(p.State, "UP") {
			up++
			speed = p.SpeedMbps
		}
	}
	if up != 1 {
		return 0
	}
	return speed
}

// mergeDeviceDetail fetches and merges detail + stats for one device,
// reporting whether either request timed out.
func mergeDeviceDetail(ctx context.Context, client *uniFiClient, siteID string, info *UniFiDeviceInfo) (timedOut bool) {
	detail, derr := client.DeviceDetail(ctx, siteID, info.ID)
	if derr == nil {
		info.UplinkDeviceID = detail.Uplink.DeviceID
		info.Radios = radiosFromDetail(detail.Interfaces.Radios)
		// Note: the integration API exposes no wired-vs-wireless(mesh) medium
		// on the device uplink — only a parent deviceId. Port state is not a
		// reliable proxy either (a PoE-injected mesh AP still links its port,
		// and "parent is an AP" covers both wired daisy-chains and mesh). So
		// medium is deliberately NOT inferred; we surface topology + the
		// uplink port's negotiated speed only, when that port is certain.
		if info.UplinkDeviceID != "" {
			info.UplinkPortSpeedMbps = uplinkPortSpeed(detail.Interfaces.Ports)
		}
	} else {
		timedOut = isUniFiTimeout(derr)
		slog.Debug("unifi device detail failed", "event", "unifi_detail", "device", info.ID, "err", derr)
	}

	stats, serr := client.DeviceStats(ctx, siteID, info.ID)
	if serr != nil {
		slog.Debug("unifi device stats failed", "event", "unifi_stats", "device", info.ID, "err", serr)
		return timedOut || isUniFiTimeout(serr)
	}
	info.UptimeSec = stats.UptimeSec
	info.UplinkTxBps = stats.Uplink.TxRateBps
	info.UplinkRxBps = stats.Uplink.RxRateBps
	info.CPUPct = stats.CPUUtilizationPct
	info.MemPct = stats.MemoryUtilizationPct
	info.LoadAvg1 = stats.LoadAverage1Min
	// Join live TX-retry rates onto the configured radios by band.
	for _, r := range stats.Interfaces.Radios {
		if r.TxRetriesPct == nil {
			continue
		}
		for i := range info.Radios {
			if info.Radios[i].Band == r.FrequencyGHz {
				info.Radios[i].TxRetriesPct = r.TxRetriesPct
			}
		}
	}
	return timedOut
}

// radiosFromDetail converts the detail radio entries into UI radio infos.
func radiosFromDetail(radios []uniFiRadio) []UniFiRadioInfo {
	if len(radios) == 0 {
		return nil
	}
	out := make([]UniFiRadioInfo, 0, len(radios))
	for _, r := range radios {
		out = append(out, UniFiRadioInfo{
			Band:        r.FrequencyGHz,
			Channel:     r.Channel,
			WidthMHz:    r.ChannelWidthMHz,
			Standard:    r.WLANStandard,
			TxPowerMode: r.TxPowerMode,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Band < out[j].Band })
	return out
}

// resolveUplinks turns each device's uplink device id into a parent name for
// topology display. The wired/wireless medium is decided from port state in
// mergeDeviceDetail — NOT from the parent device type. Runs after
// enrichDeviceDetails so every UplinkDeviceID is populated.
func resolveUplinks(infos []UniFiDeviceInfo) {
	byID := make(map[string]*UniFiDeviceInfo, len(infos))
	for i := range infos {
		byID[infos[i].ID] = &infos[i]
	}
	for i := range infos {
		if infos[i].UplinkDeviceID == "" {
			continue
		}
		if parent, ok := byID[infos[i].UplinkDeviceID]; ok {
			infos[i].UplinkName = parent.Name
		}
	}
}

// ensureClient returns the HTTP client, rebuilding it when the controller
// URL / API key / TLS setting / site changed since the last tick. fresh
// reports a rebuild, i.e. nothing has been polled with these settings yet.
func (p *UniFiPoller) ensureClient(cfg Config) (client *uniFiClient, fresh bool) {
	key := cfg.UniFiControllerURL + "\x00" + cfg.UniFiAPIKey + "\x00" + strconv.FormatBool(cfg.UniFiAllowInsecureTLS) + "\x00" + cfg.UniFiSite
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client == nil || p.clientKey != key {
		p.client = newUniFiClient(cfg.UniFiControllerURL, cfg.UniFiAPIKey, cfg.UniFiAllowInsecureTLS)
		p.clientKey = key
		p.appVersion = ""
		fresh = true
	}
	return p.client, fresh
}

// cachedAppVersion fetches /info once per client lifetime (best-effort).
func (p *UniFiPoller) cachedAppVersion(ctx context.Context, client *uniFiClient) string {
	p.mu.RLock()
	v := p.appVersion
	p.mu.RUnlock()
	if v != "" {
		return v
	}
	info, err := client.Info(ctx)
	if err != nil || info.ApplicationVersion == "" {
		return ""
	}
	p.mu.Lock()
	p.appVersion = info.ApplicationVersion
	p.mu.Unlock()
	return info.ApplicationVersion
}

// publish stores the snapshot under lock and emits it after releasing —
// same emit-off-lock rule as the rest of the app.
func (p *UniFiPoller) publish(status UniFiStatus, devices []UniFiDeviceInfo) {
	p.mu.Lock()
	p.status = status
	p.devices = devices
	ctx := p.wailsCtx
	p.mu.Unlock()

	if ctx != nil {
		wailsruntime.EventsEmit(ctx, p.eventName, status)
	}
}

func (p *UniFiPoller) setHiddenWLANs(wlans []uniFiWLAN) {
	p.mu.Lock()
	p.hiddenWLANs = wlans
	p.mu.Unlock()
}

// ResolveAPNames maps arbitrary BSSIDs (e.g. from roaming history, whose APs
// may no longer be in scan range) to controller device names using the same
// matching heuristic as scan enrichment. Unmatched BSSIDs are omitted.
func (p *UniFiPoller) ResolveAPNames(bssids []string) map[string]string {
	p.mu.RLock()
	devices := p.devices
	p.mu.RUnlock()

	out := make(map[string]string)
	if len(devices) == 0 {
		return out
	}
	for _, bssid := range bssids {
		if bssid == "" {
			continue
		}
		if d, ok := matchUniFiDevice(devices, bssid); ok && d.Name != "" {
			out[bssid] = d.Name
		}
	}
	return out
}

// Snapshot returns the last published status for the synchronous
// GetUniFiStatus binding (UI hydration on mount).
func (p *UniFiPoller) Snapshot() UniFiStatus {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := p.status
	if n := len(p.status.Devices); n > 0 {
		out.Devices = make([]UniFiDeviceInfo, n)
		copy(out.Devices, p.status.Devices)
	}
	return out
}

// EnrichAccessPoints joins controller device records onto freshly scanned
// APs by BSSID. Runs in the scan path before aggregation; cheap map/slice
// work only, no I/O.
func (p *UniFiPoller) EnrichAccessPoints(aps []AccessPoint) {
	p.mu.RLock()
	devices := p.devices
	hiddenWLANs := p.hiddenWLANs
	p.mu.RUnlock()
	if len(devices) == 0 {
		return
	}
	// Hidden BSSIDs that could be the hidden WLAN, per device + band.
	hiddenCandidates := map[string][]int{}
	for i := range aps {
		d, ok := matchUniFiDevice(devices, aps[i].BSSID)
		if !ok {
			continue
		}
		aps[i].UniFiName = d.Name
		aps[i].UniFiModel = d.Model
		aps[i].UniFiIP = d.IP
		aps[i].UniFiState = d.State
		aps[i].UniFiClientCount = d.ClientCount
		aps[i].UniFiDeviceID = d.ID
		for _, r := range d.Radios {
			if aps[i].Band == strconv.FormatFloat(r.Band, 'f', -1, 64)+"GHz" {
				aps[i].UniFiPowerMode = r.TxPowerMode
			}
		}
		if aps[i].SSID == "" {
			for _, w := range hiddenWLANs {
				if wlanCouldBe(w, d.ID, &aps[i]) {
					key := d.ID + "|" + aps[i].Band
					hiddenCandidates[key] = append(hiddenCandidates[key], i)
					break
				}
			}
		}
	}
	// APs also broadcast hidden BSSIDs of their own (e.g. wireless mesh). If
	// two on the same radio fit, there's no telling which is the WLAN: label
	// neither. A lone fit is still an inference; the UI words it as "likely".
	for _, idx := range hiddenCandidates {
		if len(idx) == 1 {
			aps[idx[0]].UniFiHiddenSSID = hiddenWLANs[0].displayName()
		}
	}
}

// pickUniFiSite selects the configured site by id or name (case-insensitive);
// an empty preference means the first site — the common single-site setup.
func pickUniFiSite(sites []uniFiSite, preferred string) (uniFiSite, bool) {
	if len(sites) == 0 {
		return uniFiSite{}, false
	}
	if preferred == "" {
		return sites[0], true
	}
	for _, s := range sites {
		if strings.EqualFold(s.ID, preferred) || strings.EqualFold(s.Name, preferred) {
			return s, true
		}
	}
	return uniFiSite{}, false
}

// matchUniFiDevice finds the controller device a scanned BSSID belongs to.
//
// UniFi APs derive per-SSID/per-radio BSSIDs from the device base MAC using
// (at least) three schemes seen in the field:
//   - first octet mutated into locally-administered variants (68→6a→6e→…);
//   - last octet incremented per additional SSID (older UAP models);
//   - 4th octet stepped in 0x10 strides per SSID (U6/U7 era: 94→a4→b4→…),
//     wrapping past 0xff (f4→04).
//
// The heuristic: exact match first; otherwise ignore the first octet, anchor
// on octets 2-3 (OUI tail), and accept either a small last-octet delta or a
// 0x10-stride 4th-octet delta with the remaining octets identical. Candidates
// are scored (smaller = closer); ties across devices are treated as ambiguous
// and skipped rather than mis-labelled.
func matchUniFiDevice(devices []UniFiDeviceInfo, bssid string) (UniFiDeviceInfo, bool) {
	b := normalizeMAC(bssid)
	if b == "" {
		return UniFiDeviceInfo{}, false
	}

	for _, d := range devices {
		if d.MAC == b {
			return d, true
		}
	}

	bOct, ok := macOctets(b)
	if !ok {
		return UniFiDeviceInfo{}, false
	}

	bestScore := -1
	bestCount := 0
	candidates := 0
	var best UniFiDeviceInfo
	for _, d := range devices {
		dOct, ok := macOctets(d.MAC)
		if !ok {
			continue
		}
		score := uniFiBSSIDScore(dOct, bOct)
		if score < 0 {
			continue
		}
		candidates++
		switch {
		case bestScore < 0 || score < bestScore:
			bestScore = score
			bestCount = 1
			best = d
		case score == bestScore:
			bestCount++
		}
	}
	// A stride plus a shifted last octet fits neighbouring units almost equally
	// well, so there it takes a sole candidate.
	if bestScore >= uniFiStrideOffsetScore && candidates > 1 {
		return UniFiDeviceInfo{}, false
	}
	if bestScore >= 0 && bestCount == 1 {
		return best, true
	}
	return UniFiDeviceInfo{}, false
}

// isRandomizedMAC reports whether a MAC is locally administered (the
// second-least-significant bit of the first octet is set) — the hallmark of an
// OS-generated privacy/randomized MAC. Useful context for a tech: such clients
// won't OUI-resolve to a real vendor and rotate their address.
func isRandomizedMAC(mac string) bool {
	oct, ok := macOctets(mac)
	if !ok {
		return false
	}
	return oct[0]&0x02 != 0
}

// macOctets parses a normalized MAC into six byte values.
func macOctets(mac string) ([6]int, bool) {
	var out [6]int
	parts := strings.Split(mac, ":")
	if len(parts) != 6 {
		return out, false
	}
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 16, 8)
		if err != nil {
			return out, false
		}
		out[i] = int(v)
	}
	return out, true
}

// uniFiStrideOffsetScore is the lowest score of a match that needs both a
// 4th-octet stride and a shifted last octet.
const uniFiStrideOffsetScore = 24

// uniFiBSSIDScore rates how plausibly bssid derives from a device base MAC.
// Returns -1 for no match; lower non-negative scores are closer matches.
// The first octet is ignored entirely (locally-administered variants).
func uniFiBSSIDScore(dev, bssid [6]int) int {
	if dev[1] != bssid[1] || dev[2] != bssid[2] {
		return -1
	}
	d3 := absInt(dev[3] - bssid[3])
	d3 = min(d3, 0x100-d3) // the stride wraps within the octet
	d4 := absInt(dev[4] - bssid[4])
	d5 := absInt(dev[5] - bssid[5])

	// Last-octet increment scheme: octets 4-5 identical, small final delta.
	const maxLastOctetDelta = 15
	if d3 == 0 && d4 == 0 && d5 <= maxLastOctetDelta {
		return d5
	}
	// 4th-octet stride scheme: octet 5 identical, 4th octet stepped in 0x10
	// increments (low nibble preserved), up to 7 SSIDs out. Some APs also give
	// each radio its own last octet, so allow a small delta there. The last
	// octet dominates the score: it tells neighbouring units apart, while the
	// stride only counts SSIDs.
	const maxStrideLastOctetDelta = 3
	offset := bssid[5] - dev[5] // radios count up from the base MAC
	if d4 == 0 && offset >= 0 && offset <= maxStrideLastOctetDelta && d3 != 0 && d3 <= 0x70 && d3%0x10 == 0 {
		return uniFiStrideOffsetScore - 8 + 8*offset + d3/0x10
	}
	return -1
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
