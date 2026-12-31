package main

// Client for the official UniFi Network Integration API (Network
// Application >= 9.x), the API-key-authenticated HTTP API generated from
// Settings -> Control Plane -> Integrations in the UniFi console.
//
// Auth is a stateless `X-API-KEY` header — no cookie login/logout like the
// legacy /api/s/{site} API. On UniFi OS consoles (UDM/UDR/CloudKey) the API
// is served under /proxy/network/integration/v1; self-hosted Network Server
// installs expose the same routes without the /proxy/network prefix, so the
// client probes both once and caches the working base path.
//
// Controllers ship with self-signed TLS certificates by default; TLS
// verification is only relaxed when the user opts in via
// `unifi_allow_insecure_tls` (see config.go).

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

var uniFiBasePathCandidates = []string{
	"/proxy/network/integration/v1", // UniFi OS consoles
	"/integration/v1",               // self-hosted Network Server
}

const (
	uniFiRequestTimeout = 15 * time.Second
	uniFiPageLimit      = 200
	uniFiMaxPages       = 50 // hard stop: 10k records is far beyond any sane site
)

type uniFiSite struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type uniFiDevice struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Model             string   `json:"model"`
	MACAddress        string   `json:"macAddress"`
	IPAddress         string   `json:"ipAddress"`
	State             string   `json:"state"` // e.g. ONLINE / OFFLINE
	FirmwareVersion   string   `json:"firmwareVersion"`
	FirmwareUpdatable bool     `json:"firmwareUpdatable"`
	Features          []string `json:"features"` // "accessPoint" / "switching" / "gateway"
}

// uniFiRadio is one radio entry from the device-detail interfaces block:
// controller-configured channel/width/band, no live stats.
type uniFiRadio struct {
	Channel         int     `json:"channel"`
	ChannelWidthMHz int     `json:"channelWidthMHz"`
	FrequencyGHz    float64 `json:"frequencyGHz"`
	WLANStandard    string  `json:"wlanStandard"`
	TxPowerMode     string  `json:"txPowerMode"`
}

// uniFiPort is one physical port from the device-detail interfaces block. The
// port State (UP/DOWN) is how a wired uplink is distinguished from a wireless
// mesh uplink: the device uplink object itself carries no medium field.
type uniFiPort struct {
	Idx          int    `json:"idx"`
	Connector    string `json:"connector"` // RJ45 / SFP / ...
	State        string `json:"state"`     // UP / DOWN / UNKNOWN
	SpeedMbps    int    `json:"speedMbps"`
	MaxSpeedMbps int    `json:"maxSpeedMbps"`
}

// uniFiDeviceDetail is GET /sites/{id}/devices/{id}. It adds the uplink and
// radio/port configuration not present in the list overview. Parsed
// tolerantly: missing sub-objects just decode to zero values.
type uniFiDeviceDetail struct {
	Uplink struct {
		DeviceID string `json:"deviceId"`
	} `json:"uplink"`
	Interfaces struct {
		Radios []uniFiRadio `json:"radios"`
		Ports  []uniFiPort  `json:"ports"`
	} `json:"interfaces"`
}

// uniFiDeviceStats is GET /sites/{id}/devices/{id}/statistics/latest — the
// live health snapshot (uptime, CPU/memory/load, uplink throughput, per-radio
// TX retry rate). Gauges are pointers because the API marks them optional and
// a missing value must not be mistaken for a real 0.
type uniFiDeviceStats struct {
	UptimeSec            int64    `json:"uptimeSec"`
	CPUUtilizationPct    *float64 `json:"cpuUtilizationPct"`
	MemoryUtilizationPct *float64 `json:"memoryUtilizationPct"`
	LoadAverage1Min      *float64 `json:"loadAverage1Min"`
	Uplink               struct {
		TxRateBps int64 `json:"txRateBps"`
		RxRateBps int64 `json:"rxRateBps"`
	} `json:"uplink"`
	Interfaces struct {
		Radios []struct {
			FrequencyGHz float64  `json:"frequencyGHz"`
			TxRetriesPct *float64 `json:"txRetriesPct"`
		} `json:"radios"`
	} `json:"interfaces"`
}

// uniFiClientRecord is one entry from the connected-clients endpoint. For
// wireless clients UplinkDeviceID identifies the AP the client is associated
// with, which is how per-AP client counts are derived.
type uniFiClientRecord struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	MACAddress     string `json:"macAddress"`
	IPAddress      string `json:"ipAddress"`
	Type           string `json:"type"`        // WIRED / WIRELESS / VPN
	ConnectedAt    string `json:"connectedAt"` // ISO-8601; session start
	UplinkDeviceID string `json:"uplinkDeviceId"`
	Access         struct {
		Type string `json:"type"` // GUEST / DEFAULT
	} `json:"access"`
}

type uniFiInfo struct {
	ApplicationVersion string `json:"applicationVersion"`
}

// uniFiWLAN is one configured SSID broadcast. The published API (v11.1.69)
// reports the hidden flag as `hideName`, and only from the per-broadcast
// details endpoint. ssid/hidden/hideSsid are tolerated as undocumented
// variants for the older /wlans path.
type uniFiWLAN struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	SSID     string `json:"ssid"`
	Enabled  *bool  `json:"enabled"`
	HideName *bool  `json:"hideName"`
	Hidden   *bool  `json:"hidden"`
	HideSSID *bool  `json:"hideSsid"`

	// Where the WLAN is broadcast. Empty frequencies = not reported; nil
	// filter = every AP.
	FrequenciesGHz []float64 `json:"broadcastingFrequenciesGHz"`
	DeviceFilter   *struct {
		Type      string   `json:"type"` // DEVICES / DEVICE_TAGS
		DeviceIDs []string `json:"deviceIds"`
	} `json:"broadcastingDeviceFilter"`
	Security struct {
		Type string `json:"type"` // OPEN / WPA2_PERSONAL / WPA2_WPA3_PERSONAL / ...
	} `json:"securityConfiguration"`
}

func (w uniFiWLAN) isEnabled() bool { return w.Enabled == nil || *w.Enabled }

// hiddenFlag returns whether the SSID is hidden, and whether the controller
// reported that at all.
func (w uniFiWLAN) hiddenFlag() (hidden, known bool) {
	for _, f := range []*bool{w.HideName, w.Hidden, w.HideSSID} {
		if f != nil {
			known = true
			hidden = hidden || *f
		}
	}
	return hidden, known
}

func (w uniFiWLAN) displayName() string {
	if w.SSID != "" {
		return w.SSID
	}
	return w.Name
}

// errUniFiNotFound marks an HTTP 404 so callers can distinguish "endpoint
// not available on this controller version" from real failures.
var errUniFiNotFound = errors.New("not found")

// uniFiHTTPError is an HTTP failure other than an auth rejection or 404.
type uniFiHTTPError struct {
	status int
	path   string
}

func (e *uniFiHTTPError) Error() string {
	return fmt.Sprintf("unifi: HTTP %d for %s", e.status, e.path)
}

// errUniFiWLANUnsupported is returned once WLAN listing has been probed and
// found unavailable; callers should stop asking.
var errUniFiWLANUnsupported = errors.New("unifi: wlan listing not supported by this controller")

// uniFiWLANPathCandidates are the known homes of the SSID-broadcast list
// across Network app versions, probed in order (documented path first).
var uniFiWLANPathCandidates = []string{
	"/sites/%s/wifi/broadcasts",
	"/sites/%s/wlans",
}

// uniFiPage is the pagination envelope every v1 list endpoint uses.
type uniFiPage[T any] struct {
	Offset     int `json:"offset"`
	Limit      int `json:"limit"`
	Count      int `json:"count"`
	TotalCount int `json:"totalCount"`
	Data       []T `json:"data"`
}

type uniFiClient struct {
	controllerURL string
	apiKey        string
	httpClient    *http.Client

	mu              sync.Mutex
	apiBase         string // resolved controllerURL + base path; "" until discovered
	wlanPath        string // resolved WLAN list path pattern; "" until probed
	wlanUnsupported bool   // set when no WLAN path candidate worked
}

func newUniFiClient(controllerURL, apiKey string, allowInsecureTLS bool) *uniFiClient {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
	}
	if allowInsecureTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &uniFiClient{
		controllerURL: strings.TrimRight(controllerURL, "/"),
		apiKey:        apiKey,
		httpClient: &http.Client{
			Timeout:   uniFiRequestTimeout,
			Transport: transport,
		},
	}
}

// resolveAPIBase discovers which base path this controller serves the
// Integration API under. A 401/403 still identifies the path (the route
// exists; the key is wrong) so it is cached too and the real request will
// surface the auth error.
func (c *uniFiClient) resolveAPIBase(ctx context.Context) (string, error) {
	c.mu.Lock()
	base := c.apiBase
	c.mu.Unlock()
	if base != "" {
		return base, nil
	}

	var lastErr error
	for _, candidate := range uniFiBasePathCandidates {
		probe := c.controllerURL + candidate + "/sites?limit=1"
		status, _, err := c.doRaw(ctx, probe)
		if err != nil {
			lastErr = err
			continue
		}
		if status == http.StatusOK || status == http.StatusUnauthorized || status == http.StatusForbidden {
			resolved := c.controllerURL + candidate
			c.mu.Lock()
			c.apiBase = resolved
			c.mu.Unlock()
			return resolved, nil
		}
		lastErr = fmt.Errorf("unexpected status %d probing %s", status, candidate)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("integration API not found on controller")
	}
	return "", fmt.Errorf("unifi: could not locate integration API at %s: %w", c.controllerURL, lastErr)
}

func (c *uniFiClient) doRaw(ctx context.Context, url string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("X-API-KEY", c.apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

// getJSON fetches base+path and decodes the response into out, translating
// the common failure statuses into actionable error text for the UI.
func (c *uniFiClient) getJSON(ctx context.Context, path string, out any) error {
	base, err := c.resolveAPIBase(ctx)
	if err != nil {
		return err
	}
	status, body, err := c.doRaw(ctx, base+path)
	if err != nil {
		return fmt.Errorf("unifi: request %s failed: %w", path, err)
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("unifi: API key rejected (HTTP %d) — check the key in Settings", status)
	case status == http.StatusNotFound:
		return fmt.Errorf("unifi: endpoint %s: %w", path, errUniFiNotFound)
	case status != http.StatusOK:
		return &uniFiHTTPError{status: status, path: path}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("unifi: decode %s: %w", path, err)
	}
	return nil
}

// fetchAllPages walks a paginated v1 list endpoint until totalCount is
// reached (or a short/empty page ends the walk). pathFn receives the offset.
func fetchAllPages[T any](ctx context.Context, c *uniFiClient, path string) ([]T, error) {
	var all []T
	offset := 0
	for page := 0; page < uniFiMaxPages; page++ {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		var envelope uniFiPage[T]
		if err := c.getJSON(ctx, fmt.Sprintf("%s%soffset=%d&limit=%d", path, sep, offset, uniFiPageLimit), &envelope); err != nil {
			return nil, err
		}
		all = append(all, envelope.Data...)
		offset += len(envelope.Data)
		if len(envelope.Data) == 0 || offset >= envelope.TotalCount {
			break
		}
	}
	return all, nil
}

func (c *uniFiClient) Info(ctx context.Context) (uniFiInfo, error) {
	var info uniFiInfo
	err := c.getJSON(ctx, "/info", &info)
	return info, err
}

func (c *uniFiClient) Sites(ctx context.Context) ([]uniFiSite, error) {
	return fetchAllPages[uniFiSite](ctx, c, "/sites")
}

func (c *uniFiClient) Devices(ctx context.Context, siteID string) ([]uniFiDevice, error) {
	return fetchAllPages[uniFiDevice](ctx, c, "/sites/"+siteID+"/devices")
}

func (c *uniFiClient) Clients(ctx context.Context, siteID string) ([]uniFiClientRecord, error) {
	return fetchAllPages[uniFiClientRecord](ctx, c, "/sites/"+siteID+"/clients")
}

// DeviceDetail fetches uplink + radio configuration for one device.
func (c *uniFiClient) DeviceDetail(ctx context.Context, siteID, deviceID string) (uniFiDeviceDetail, error) {
	var d uniFiDeviceDetail
	err := c.getJSON(ctx, "/sites/"+siteID+"/devices/"+deviceID, &d)
	return d, err
}

// DeviceStats fetches the latest live health snapshot for one device.
func (c *uniFiClient) DeviceStats(ctx context.Context, siteID, deviceID string) (uniFiDeviceStats, error) {
	var s uniFiDeviceStats
	err := c.getJSON(ctx, "/sites/"+siteID+"/devices/"+deviceID+"/statistics/latest", &s)
	return s, err
}

// WLANs lists the configured SSID broadcasts. The endpoint path moved across
// Network app versions, so candidates are probed once; a controller that
// serves none of them is remembered as unsupported and the feature (hidden
// SSID naming) degrades. Enabled WLANs whose list entry lacks the hidden flag
// are completed from the details endpoint; if any of those requests fails the
// whole call fails, because the hidden set would be incomplete.
func (c *uniFiClient) WLANs(ctx context.Context, siteID string) ([]uniFiWLAN, error) {
	c.mu.Lock()
	path := c.wlanPath
	unsupported := c.wlanUnsupported
	c.mu.Unlock()

	if unsupported {
		return nil, errUniFiWLANUnsupported
	}
	if path != "" {
		return c.fetchWLANs(ctx, fmt.Sprintf(path, siteID))
	}

	var lastErr error

	for _, candidate := range uniFiWLANPathCandidates {
		listPath := fmt.Sprintf(candidate, siteID)
		wlans, err := fetchAllPages[uniFiWLAN](ctx, c, listPath)
		if err == nil {
			c.mu.Lock()
			c.wlanPath = candidate
			c.mu.Unlock()
			return c.completeWLANs(ctx, listPath, wlans)
		}
		if errors.Is(err, errUniFiNotFound) {
			continue
		}
		var httpErr *uniFiHTTPError
		if !errors.As(err, &httpErr) {
			// Auth/network problem — the other candidate would fail the same way.
			return nil, err
		}
		// Some versions answer unknown routes with 400/405 rather than 404.
		lastErr = err
	}
	if lastErr != nil {
		// Not a clean "endpoint absent": may be transient, so retry next poll.
		return nil, lastErr
	}

	c.mu.Lock()
	c.wlanUnsupported = true
	c.mu.Unlock()
	return nil, errUniFiWLANUnsupported
}

func (c *uniFiClient) fetchWLANs(ctx context.Context, listPath string) ([]uniFiWLAN, error) {
	wlans, err := fetchAllPages[uniFiWLAN](ctx, c, listPath)
	if err != nil {
		return nil, err
	}
	return c.completeWLANs(ctx, listPath, wlans)
}

// completeWLANs replaces enabled entries that lack the hidden flag with their
// details record.
func (c *uniFiClient) completeWLANs(ctx context.Context, listPath string, wlans []uniFiWLAN) ([]uniFiWLAN, error) {
	for i, w := range wlans {
		if _, known := w.hiddenFlag(); known || !w.isEnabled() || w.ID == "" {
			continue
		}
		var detail uniFiWLAN
		if err := c.getJSON(ctx, listPath+"/"+w.ID, &detail); err != nil {
			return nil, err
		}
		wlans[i] = detail
	}
	return wlans, nil
}
