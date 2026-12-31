<script>
    import { onMount, onDestroy } from "svelte";
    import {
        GetPowerSurvey,
        StartPowerSurvey,
        StopPowerSurvey,
    } from "../../wailsjs/go/main/App.js";
    import { EventsOn } from "../../wailsjs/runtime/runtime.js";

    let status = null;
    let error = "";
    let unsubscribe = null;

    const VERDICTS = {
        collecting: { tone: "unknown", label: "Measuring" },
        gaps: { tone: "bad", label: "Coverage gaps" },
        weak: { tone: "warn", label: "Too quiet" },
        keep: { tone: "ok", label: "Leave as is" },
        move: { tone: "warn", label: "Too close" },
        optional: { tone: "ok", label: "No problem found" },
        lower: { tone: "warn", label: "Too loud" },
    };

    onMount(async () => {
        unsubscribe = EventsOn("power:updated", (s) => {
            // A scan that was being published when the walk ended (or a new one
            // began) can still deliver an older state.
            const age = Date.parse(s.startedAt) - Date.parse(status?.startedAt);
            if (age < 0 || (age === 0 && s.running && !status.running)) return;
            status = s;
        });
        try {
            status = await GetPowerSurvey();
        } catch (err) {
            error = String(err);
        }
    });
    onDestroy(() => unsubscribe && unsubscribe());

    async function run(action) {
        error = "";
        try {
            status = await action();
        } catch (err) {
            error = String(err);
        }
    }

    const count = (n, what) => `${n} ${what}${n === 1 ? "" : "s"}`;

    $: radios = status?.radios || [];
</script>

<div class="power-check">
    <div class="head">
        <div>
            <div class="title">AP power check</div>
            <div class="sub">
                {#if status?.running}
                    Walk slowly through everywhere that needs WiFi · {status.ssid} · {count(status.scans, "scan")}
                {:else if radios.length > 0}
                    Last walk · {status.ssid} · {count(status.scans, "scan")}
                {:else}
                    Finds access points that are too loud or too quiet
                {/if}
            </div>
        </div>
        <div class="spacer"></div>
        {#if status?.running}
            <button class="action" on:click={() => run(StopPowerSurvey)}>Finish walk</button>
        {:else}
            <button class="action primary" on:click={() => run(StartPowerSurvey)}>
                {radios.length > 0 ? "Walk again" : "Start walk"}
            </button>
        {/if}
    </div>

    {#if error}
        <div class="error">{error}</div>
    {/if}

    {#if radios.length > 0}
        {#each radios as r (`${r.band}/${r.bssid}`)}
            {@const v = VERDICTS[r.verdict] || VERDICTS.collecting}
            <div class="radio">
                <div class="radio-main">
                    <div class="radio-name">
                        {r.name || r.bssid}
                        <span class="meta mono">{r.band} · ch {r.channel}</span>
                    </div>
                    <div class="summary">{r.summary}</div>
                    {#each r.reasons || [] as reason}
                        <div class="reason">{reason}</div>
                    {/each}
                    <div class="facts mono">
                        <span title="Transmit power the AP advertises in its beacon">
                            AP sends {r.txPower ? `${r.txPower} dBm` : "not reported"}{#if r.powerMode}{" "}({r.powerMode.toLowerCase()}){/if}
                        </span>
                        {#if r.samples > 0}
                            <span title="The single weakest reading is ignored, so one bad reading doesn't count">
                                heard {r.weakest} to {r.strongest} dBm
                            </span>
                        {/if}
                        {#if r.busyPct != null}
                            <span title="Average channel utilisation reported by the AP">channel {r.busyPct}% busy</span>
                        {/if}
                        <span title="Most network broadcasts heard at once on this channel, neighbours included. Each one uses airtime.">
                            {r.broadcasts} network{r.broadcasts === 1 ? "" : "s"} on channel
                        </span>
                        <span>{count(r.samples, "sample")}</span>
                    </div>
                </div>
                <span class="verdict {v.tone}">{r.verdict === "collecting" && !status.running ? "Not enough data" : v.label}</span>
            </div>
        {/each}
        <div class="note">
            Goal: at least {status.targetDbm} dBm everywhere you walked, plus 3 dB to spare.
            Each band has its own power setting, so change only the one named.
            Signals are what this device hears; a phone may hear less.
        </div>
    {:else}
        <div class="note">
            One reading from your desk can't show whether an access point is too loud. Carry this
            device through the whole area, including the furthest rooms. The weakest spot shows how
            much power can go, or where coverage is missing.
        </div>
    {/if}
</div>

<style>
    .power-check {
        background: var(--bg-2);
        border: 1px solid var(--line-1);
        border-radius: 8px;
        flex-shrink: 0;
    }
    .mono { font-family: var(--font-mono); font-variant-numeric: tabular-nums; }
    .head { display: flex; align-items: center; gap: 12px; padding: 12px 16px; }
    .title { font-size: 12px; font-weight: 600; color: var(--fg-1); }
    .sub { font-size: 11px; color: var(--fg-2); margin-top: 2px; }
    .spacer { flex: 1; }
    .action {
        padding: 6px 12px;
        border: 1px solid var(--line-2);
        border-radius: 6px;
        background: var(--bg-3);
        color: var(--fg-1);
        font: inherit;
        font-size: 12px;
        cursor: pointer;
        white-space: nowrap;
    }
    .action:hover { border-color: var(--line-3); }
    .action.primary { color: var(--acc-1); border-color: var(--acc-1-line); background: var(--acc-1-bg); }
    .error { padding: 0 16px 12px; font-size: 12px; color: var(--bad); }
    .radio {
        display: flex;
        align-items: flex-start;
        gap: 16px;
        padding: 12px 16px;
        border-top: 1px solid var(--line-1);
    }
    .radio-main { flex: 1; min-width: 0; }
    .radio-name { font-size: 13px; font-weight: 600; color: var(--fg-1); }
    .meta { margin-left: 6px; font-size: 11px; font-weight: 400; color: var(--fg-2); }
    .summary { margin-top: 4px; font-size: 12.5px; color: var(--fg-1); }
    .reason { margin-top: 4px; font-size: 12px; color: var(--fg-2); }
    .facts { display: flex; flex-wrap: wrap; gap: 4px 16px; margin-top: 8px; font-size: 11px; color: var(--fg-2); }
    .verdict {
        padding: 3px 8px;
        border: 1px solid var(--line-2);
        border-radius: 12px;
        font-size: 11px;
        white-space: nowrap;
        color: var(--fg-2);
    }
    .verdict.ok { color: var(--ok); border-color: var(--ok-line); background: var(--ok-bg); }
    .verdict.warn { color: var(--warn); border-color: var(--warn-line); background: var(--warn-bg); }
    .verdict.bad { color: var(--bad); border-color: var(--bad-line); background: var(--bad-bg); }
    .note { padding: 10px 16px 12px; border-top: 1px solid var(--line-1); font-size: 11.5px; line-height: 1.5; color: var(--fg-2); }
</style>
