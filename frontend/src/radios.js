// One physical AP radio broadcasts a separate BSSID per SSID. Those share the
// radio's airtime, so for contention they are one AP, not several.

function octets(bssid) {
    const o = (bssid || "").split(/[:-]/).map((x) => parseInt(x, 16));
    return o.length === 6 && !o.some(Number.isNaN) ? o : null;
}

function sameRadio(a, b) {
    if (a.channel !== b.channel || (a.band || "") !== (b.band || "")) return false;
    // The controller's word is final when both are matched to a device.
    if (a.unifiDeviceId && b.unifiDeviceId)
        return a.unifiDeviceId === b.unifiDeviceId;
    // Vendors derive the extra BSSIDs by changing the first octet plus either
    // the 4th octet (in 0x10 steps) or the last octet (within a block of 16).
    const x = octets(a.bssid);
    const y = octets(b.bssid);
    if (!x || !y || x[1] !== y[1] || x[2] !== y[2] || x[4] !== y[4]) return false;
    // One radio is heard at one level, give or take fading between beacons.
    // Some cards report a beacon caught from a neighbouring channel some 15 dB
    // too low, so allow for that where the addresses leave little doubt.
    const gap = Math.abs(a.signal - b.signal);
    if (x[5] === y[5]) return gap <= 20 && (x[3] & 0x0f) === (y[3] & 0x0f);
    return gap <= 10 && x[3] === y[3] && x[5] >> 4 === y[5] >> 4;
}

// A radio doesn't offer the same network twice, so two BSSIDs with the same
// name are two APs, unless the controller says otherwise.
function repeatsNetwork(group, ap) {
    return group.some(
        (m) =>
            ap.ssid &&
            m.ssid === ap.ssid &&
            !(m.unifiDeviceId && m.unifiDeviceId === ap.unifiDeviceId),
    );
}

// Groups scanned BSSIDs into radios. Each result is the connected BSSID, or
// else the strongest one (named before hidden), plus `networkCount`.
export function groupRadios(aps, connectedBSSID = "") {
    const groups = [];
    for (const ap of aps) {
        const group = groups.find(
            (g) => sameRadio(g[0], ap) && !repeatsNetwork(g, ap),
        );
        if (group) group.push(ap);
        else groups.push([ap]);
    }
    const rank = (ap) =>
        (ap.bssid || "").toLowerCase() === connectedBSSID && connectedBSSID
            ? 2
            : ap.ssid
              ? 1
              : 0;
    return groups.map((group) => {
        const lead = [...group].sort(
            (a, b) => rank(b) - rank(a) || b.signal - a.signal,
        )[0];
        return { ...lead, networkCount: group.length };
    });
}
