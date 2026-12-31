export namespace main {
	
	export class SignalDataPoint {
	    // Go type: time
	    timestamp: any;
	    signal: number;
	    bssid: string;
	
	    static createFrom(source: any = {}) {
	        return new SignalDataPoint(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.timestamp = this.convertValues(source["timestamp"], null);
	        this.signal = source["signal"];
	        this.bssid = source["bssid"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class APSignalHistory {
	    bssid: string;
	    ssid: string;
	    points: SignalDataPoint[];
	
	    static createFrom(source: any = {}) {
	        return new APSignalHistory(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.bssid = source["bssid"];
	        this.ssid = source["ssid"];
	        this.points = this.convertValues(source["points"], SignalDataPoint);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class AccessPoint {
	    bssid: string;
	    ssid: string;
	    vendor: string;
	    frequency: number;
	    channel: number;
	    channelWidth: number;
	    dfs: boolean;
	    signal: number;
	    signalQuality: number;
	    noise: number;
	    txPower: number;
	    security: string;
	    band: string;
	    // Go type: time
	    lastSeen: any;
	    capabilities: string[];
	    beaconInt: number;
	    bsstransition: boolean;
	    uapsd: boolean;
	    fastroaming: boolean;
	    dtim: number;
	    pmf: string;
	    wps: boolean;
	    bssLoadStations?: number;
	    bssLoadUtilization?: number;
	    maxPhyRate: number;
	    twtSupport: boolean;
	    neighborReport: boolean;
	    mimoStreams: number;
	    snr: number;
	    surveyUtilization: number;
	    surveyBusyMs: number;
	    surveyExtBusyMs: number;
	    maxTxPowerDbm: number;
	    securityCiphers: string[];
	    authMethods: string[];
	    bssColor: number;
	    obssPD: boolean;
	    qamSupport: number;
	    mumimo: boolean;
	    wifiGeneration: string;
	    wifiStandard: string;
	    beamforming: boolean;
	    ofdmaDownlink: boolean;
	    ofdmaUplink: boolean;
	    mlo: boolean;
	    qosSupport: boolean;
	    countryCode: string;
	    apName: string;
	    unifiName?: string;
	    unifiModel?: string;
	    unifiIp?: string;
	    unifiState?: string;
	    unifiClientCount?: number;
	    unifiDeviceId?: string;
	    unifiPowerMode?: string;
	    unifiHiddenSsid?: string;
	
	    static createFrom(source: any = {}) {
	        return new AccessPoint(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.bssid = source["bssid"];
	        this.ssid = source["ssid"];
	        this.vendor = source["vendor"];
	        this.frequency = source["frequency"];
	        this.channel = source["channel"];
	        this.channelWidth = source["channelWidth"];
	        this.dfs = source["dfs"];
	        this.signal = source["signal"];
	        this.signalQuality = source["signalQuality"];
	        this.noise = source["noise"];
	        this.txPower = source["txPower"];
	        this.security = source["security"];
	        this.band = source["band"];
	        this.lastSeen = this.convertValues(source["lastSeen"], null);
	        this.capabilities = source["capabilities"];
	        this.beaconInt = source["beaconInt"];
	        this.bsstransition = source["bsstransition"];
	        this.uapsd = source["uapsd"];
	        this.fastroaming = source["fastroaming"];
	        this.dtim = source["dtim"];
	        this.pmf = source["pmf"];
	        this.wps = source["wps"];
	        this.bssLoadStations = source["bssLoadStations"];
	        this.bssLoadUtilization = source["bssLoadUtilization"];
	        this.maxPhyRate = source["maxPhyRate"];
	        this.twtSupport = source["twtSupport"];
	        this.neighborReport = source["neighborReport"];
	        this.mimoStreams = source["mimoStreams"];
	        this.snr = source["snr"];
	        this.surveyUtilization = source["surveyUtilization"];
	        this.surveyBusyMs = source["surveyBusyMs"];
	        this.surveyExtBusyMs = source["surveyExtBusyMs"];
	        this.maxTxPowerDbm = source["maxTxPowerDbm"];
	        this.securityCiphers = source["securityCiphers"];
	        this.authMethods = source["authMethods"];
	        this.bssColor = source["bssColor"];
	        this.obssPD = source["obssPD"];
	        this.qamSupport = source["qamSupport"];
	        this.mumimo = source["mumimo"];
	        this.wifiGeneration = source["wifiGeneration"];
	        this.wifiStandard = source["wifiStandard"];
	        this.beamforming = source["beamforming"];
	        this.ofdmaDownlink = source["ofdmaDownlink"];
	        this.ofdmaUplink = source["ofdmaUplink"];
	        this.mlo = source["mlo"];
	        this.qosSupport = source["qosSupport"];
	        this.countryCode = source["countryCode"];
	        this.apName = source["apName"];
	        this.unifiName = source["unifiName"];
	        this.unifiModel = source["unifiModel"];
	        this.unifiIp = source["unifiIp"];
	        this.unifiState = source["unifiState"];
	        this.unifiClientCount = source["unifiClientCount"];
	        this.unifiDeviceId = source["unifiDeviceId"];
	        this.unifiPowerMode = source["unifiPowerMode"];
	        this.unifiHiddenSsid = source["unifiHiddenSsid"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class ChannelInfo {
	    channel: number;
	    frequency: number;
	    band: string;
	    networkCount: number;
	    networks: string[];
	    utilization: number;
	    congestionLevel: string;
	    overlappingCount: number;
	
	    static createFrom(source: any = {}) {
	        return new ChannelInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.channel = source["channel"];
	        this.frequency = source["frequency"];
	        this.band = source["band"];
	        this.networkCount = source["networkCount"];
	        this.networks = source["networks"];
	        this.utilization = source["utilization"];
	        this.congestionLevel = source["congestionLevel"];
	        this.overlappingCount = source["overlappingCount"];
	    }
	}
	export class RoamingEvent {
	    // Go type: time
	    timestamp: any;
	    previousBssid: string;
	    newBssid: string;
	    previousSignal: number;
	    newSignal: number;
	    previousChannel: number;
	    newChannel: number;
	    durationMs: number;
	
	    static createFrom(source: any = {}) {
	        return new RoamingEvent(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.timestamp = this.convertValues(source["timestamp"], null);
	        this.previousBssid = source["previousBssid"];
	        this.newBssid = source["newBssid"];
	        this.previousSignal = source["previousSignal"];
	        this.newSignal = source["newSignal"];
	        this.previousChannel = source["previousChannel"];
	        this.newChannel = source["newChannel"];
	        this.durationMs = source["durationMs"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class ClientStats {
	    connected: boolean;
	    interface: string;
	    ssid: string;
	    bssid: string;
	    localIp: string;
	    gateway: string;
	    frequency: number;
	    channel: number;
	    channelWidth: number;
	    wifiStandard: string;
	    mimoConfig: string;
	    signal: number;
	    signalAvg: number;
	    noise: number;
	    snr: number;
	    txBitrate: number;
	    rxBitrate: number;
	    txBytes: number;
	    rxBytes: number;
	    txPackets: number;
	    rxPackets: number;
	    txRetries?: number;
	    txFailed?: number;
	    retryRate?: number;
	    connectedTime: number;
	    lastAckSignal: number;
	    signalHistory: SignalDataPoint[];
	    roamingHistory: RoamingEvent[];
	
	    static createFrom(source: any = {}) {
	        return new ClientStats(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.connected = source["connected"];
	        this.interface = source["interface"];
	        this.ssid = source["ssid"];
	        this.bssid = source["bssid"];
	        this.localIp = source["localIp"];
	        this.gateway = source["gateway"];
	        this.frequency = source["frequency"];
	        this.channel = source["channel"];
	        this.channelWidth = source["channelWidth"];
	        this.wifiStandard = source["wifiStandard"];
	        this.mimoConfig = source["mimoConfig"];
	        this.signal = source["signal"];
	        this.signalAvg = source["signalAvg"];
	        this.noise = source["noise"];
	        this.snr = source["snr"];
	        this.txBitrate = source["txBitrate"];
	        this.rxBitrate = source["rxBitrate"];
	        this.txBytes = source["txBytes"];
	        this.rxBytes = source["rxBytes"];
	        this.txPackets = source["txPackets"];
	        this.rxPackets = source["rxPackets"];
	        this.txRetries = source["txRetries"];
	        this.txFailed = source["txFailed"];
	        this.retryRate = source["retryRate"];
	        this.connectedTime = source["connectedTime"];
	        this.lastAckSignal = source["lastAckSignal"];
	        this.signalHistory = this.convertValues(source["signalHistory"], SignalDataPoint);
	        this.roamingHistory = this.convertValues(source["roamingHistory"], RoamingEvent);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class Config {
	    scanIntervalSeconds: number;
	    signalHistoryMinutes: number;
	    roamingHistorySize: number;
	    defaultInterface: string;
	    latencyTargets: string[];
	    reportTemplatePath: string;
	    unifiControllerUrl: string;
	    unifiApiKey: string;
	    unifiSite: string;
	    unifiAllowInsecureTls: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Config(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.scanIntervalSeconds = source["scanIntervalSeconds"];
	        this.signalHistoryMinutes = source["signalHistoryMinutes"];
	        this.roamingHistorySize = source["roamingHistorySize"];
	        this.defaultInterface = source["defaultInterface"];
	        this.latencyTargets = source["latencyTargets"];
	        this.reportTemplatePath = source["reportTemplatePath"];
	        this.unifiControllerUrl = source["unifiControllerUrl"];
	        this.unifiApiKey = source["unifiApiKey"];
	        this.unifiSite = source["unifiSite"];
	        this.unifiAllowInsecureTls = source["unifiAllowInsecureTls"];
	    }
	}
	export class LatencyProbe {
	    // Go type: time
	    timestamp: any;
	    target: string;
	    label: string;
	    rttMs: number;
	    lost: boolean;
	    transport: string;
	
	    static createFrom(source: any = {}) {
	        return new LatencyProbe(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.timestamp = this.convertValues(source["timestamp"], null);
	        this.target = source["target"];
	        this.label = source["label"];
	        this.rttMs = source["rttMs"];
	        this.lost = source["lost"];
	        this.transport = source["transport"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class LatencyStats {
	    windowSeconds: number;
	    samples: number;
	    minMs: number;
	    avgMs: number;
	    maxMs: number;
	    stddevMs: number;
	    lossPercent: number;
	
	    static createFrom(source: any = {}) {
	        return new LatencyStats(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.windowSeconds = source["windowSeconds"];
	        this.samples = source["samples"];
	        this.minMs = source["minMs"];
	        this.avgMs = source["avgMs"];
	        this.maxMs = source["maxMs"];
	        this.stddevMs = source["stddevMs"];
	        this.lossPercent = source["lossPercent"];
	    }
	}
	export class LatencyTargetSummary {
	    label: string;
	    target: string;
	    transport: string;
	    available: boolean;
	    lastProbe?: LatencyProbe;
	    windows: LatencyStats[];
	    history: LatencyProbe[];
	
	    static createFrom(source: any = {}) {
	        return new LatencyTargetSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.label = source["label"];
	        this.target = source["target"];
	        this.transport = source["transport"];
	        this.available = source["available"];
	        this.lastProbe = this.convertValues(source["lastProbe"], LatencyProbe);
	        this.windows = this.convertValues(source["windows"], LatencyStats);
	        this.history = this.convertValues(source["history"], LatencyProbe);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class Network {
	    ssid: string;
	    accessPoints: AccessPoint[];
	    bestSignal: number;
	    bestSignalAP: string;
	    channel: number;
	    security: string;
	    apCount: number;
	    hasIssues: boolean;
	    issueMessages: string[];
	
	    static createFrom(source: any = {}) {
	        return new Network(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ssid = source["ssid"];
	        this.accessPoints = this.convertValues(source["accessPoints"], AccessPoint);
	        this.bestSignal = source["bestSignal"];
	        this.bestSignalAP = source["bestSignalAP"];
	        this.channel = source["channel"];
	        this.security = source["security"];
	        this.apCount = source["apCount"];
	        this.hasIssues = source["hasIssues"];
	        this.issueMessages = source["issueMessages"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class RoamingQualityReport {
	    totalRoams: number;
	    goodRoams: number;
	    badRoams: number;
	    avgSignalChange: number;
	    excessiveRoaming: boolean;
	    stickyClient: boolean;
	    timeSinceLastRoam?: string;
	    roamingAdvice: string;
	    avgRoamDurationMs: number;
	    maxRoamDurationMs: number;
	    slowRoamCount: number;
	    slowRoamThresholdMs: number;
	
	    static createFrom(source: any = {}) {
	        return new RoamingQualityReport(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.totalRoams = source["totalRoams"];
	        this.goodRoams = source["goodRoams"];
	        this.badRoams = source["badRoams"];
	        this.avgSignalChange = source["avgSignalChange"];
	        this.excessiveRoaming = source["excessiveRoaming"];
	        this.stickyClient = source["stickyClient"];
	        this.timeSinceLastRoam = source["timeSinceLastRoam"];
	        this.roamingAdvice = source["roamingAdvice"];
	        this.avgRoamDurationMs = source["avgRoamDurationMs"];
	        this.maxRoamDurationMs = source["maxRoamDurationMs"];
	        this.slowRoamCount = source["slowRoamCount"];
	        this.slowRoamThresholdMs = source["slowRoamThresholdMs"];
	    }
	}
	
	export class UniFiClientInfo {
	    name?: string;
	    mac: string;
	    ip?: string;
	    vendor?: string;
	    guest?: boolean;
	    randomized?: boolean;
	    connectedAt?: string;
	
	    static createFrom(source: any = {}) {
	        return new UniFiClientInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.mac = source["mac"];
	        this.ip = source["ip"];
	        this.vendor = source["vendor"];
	        this.guest = source["guest"];
	        this.randomized = source["randomized"];
	        this.connectedAt = source["connectedAt"];
	    }
	}
	export class PowerRadioReport {
	    name?: string;
	    bssid: string;
	    band: string;
	    channel: number;
	    txPower: number;
	    powerMode?: string;
	    samples: number;
	    strongest: number;
	    weakest: number;
	    missedScans: number;
	    busyPct?: number;
	    broadcasts: number;
	    verdict: string;
	    reduceDb: number;
	    summary: string;
	    reasons: string[];
	
	    static createFrom(source: any = {}) {
	        return new PowerRadioReport(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.bssid = source["bssid"];
	        this.band = source["band"];
	        this.channel = source["channel"];
	        this.txPower = source["txPower"];
	        this.powerMode = source["powerMode"];
	        this.samples = source["samples"];
	        this.strongest = source["strongest"];
	        this.weakest = source["weakest"];
	        this.missedScans = source["missedScans"];
	        this.busyPct = source["busyPct"];
	        this.broadcasts = source["broadcasts"];
	        this.verdict = source["verdict"];
	        this.reduceDb = source["reduceDb"];
	        this.summary = source["summary"];
	        this.reasons = source["reasons"];
	    }
	}
	export class PowerSurveyStatus {
	    running: boolean;
	    ssid: string;
	    // Go type: time
	    startedAt: any;
	    scans: number;
	    targetDbm: number;
	    radios: PowerRadioReport[];
	
	    static createFrom(source: any = {}) {
	        return new PowerSurveyStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.ssid = source["ssid"];
	        this.startedAt = this.convertValues(source["startedAt"], null);
	        this.scans = source["scans"];
	        this.targetDbm = source["targetDbm"];
	        this.radios = this.convertValues(source["radios"], PowerRadioReport);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class UniFiRadioInfo {
	    band: number;
	    channel?: number;
	    widthMhz?: number;
	    standard?: string;
	    txPowerMode?: string;
	    txRetriesPct?: number;
	
	    static createFrom(source: any = {}) {
	        return new UniFiRadioInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.band = source["band"];
	        this.channel = source["channel"];
	        this.widthMhz = source["widthMhz"];
	        this.standard = source["standard"];
	        this.txPowerMode = source["txPowerMode"];
	        this.txRetriesPct = source["txRetriesPct"];
	    }
	}
	export class UniFiDeviceInfo {
	    id: string;
	    name: string;
	    model: string;
	    mac: string;
	    ip: string;
	    state: string;
	    firmwareVersion?: string;
	    clientCount?: number;
	    clients?: UniFiClientInfo[];
	    isAccessPoint?: boolean;
	    firmwareUpdatable?: boolean;
	    uplinkDeviceId?: string;
	    uplinkName?: string;
	    uplinkPortSpeedMbps?: number;
	    uptimeSec?: number;
	    cpuPct?: number;
	    memPct?: number;
	    loadAvg1?: number;
	    uplinkTxBps?: number;
	    uplinkRxBps?: number;
	    radios?: UniFiRadioInfo[];
	
	    static createFrom(source: any = {}) {
	        return new UniFiDeviceInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.model = source["model"];
	        this.mac = source["mac"];
	        this.ip = source["ip"];
	        this.state = source["state"];
	        this.firmwareVersion = source["firmwareVersion"];
	        this.clientCount = source["clientCount"];
	        this.clients = this.convertValues(source["clients"], UniFiClientInfo);
	        this.isAccessPoint = source["isAccessPoint"];
	        this.firmwareUpdatable = source["firmwareUpdatable"];
	        this.uplinkDeviceId = source["uplinkDeviceId"];
	        this.uplinkName = source["uplinkName"];
	        this.uplinkPortSpeedMbps = source["uplinkPortSpeedMbps"];
	        this.uptimeSec = source["uptimeSec"];
	        this.cpuPct = source["cpuPct"];
	        this.memPct = source["memPct"];
	        this.loadAvg1 = source["loadAvg1"];
	        this.uplinkTxBps = source["uplinkTxBps"];
	        this.uplinkRxBps = source["uplinkRxBps"];
	        this.radios = this.convertValues(source["radios"], UniFiRadioInfo);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	
	export class UniFiStatus {
	    configured: boolean;
	    connected: boolean;
	    error?: string;
	    controllerUrl?: string;
	    applicationVersion?: string;
	    siteId?: string;
	    siteName?: string;
	    devices?: UniFiDeviceInfo[];
	    wirelessClients?: number;
	    wiredClients?: number;
	    // Go type: time
	    lastUpdated: any;
	
	    static createFrom(source: any = {}) {
	        return new UniFiStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.configured = source["configured"];
	        this.connected = source["connected"];
	        this.error = source["error"];
	        this.controllerUrl = source["controllerUrl"];
	        this.applicationVersion = source["applicationVersion"];
	        this.siteId = source["siteId"];
	        this.siteName = source["siteName"];
	        this.devices = this.convertValues(source["devices"], UniFiDeviceInfo);
	        this.wirelessClients = source["wirelessClients"];
	        this.wiredClients = source["wiredClients"];
	        this.lastUpdated = this.convertValues(source["lastUpdated"], null);
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

