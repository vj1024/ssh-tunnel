// Runtime narrowing of untyped engine results. Anything that does not match
// the documented engine JSON shapes throws instead of leaking `any` upward.

import { ApiError } from "./errors";
import type {
  AuthType,
  Config,
  ConnState,
  EngineEvent,
  EngineState,
  KeepAlive,
  KeyCheck,
  KeyFile,
  LogEntry,
  LogLevel,
  LogsPage,
  PlatformInfo,
  Server,
  ServerStatus,
  Settings,
  StatusError,
  Tunnel,
  TunnelState,
  TunnelStatus,
  TunnelType,
} from "./types";

type Rec = Record<string, unknown>;

function bad(what: string): never {
  throw new ApiError("bad_response", `后端返回了无法解析的数据: ${what}`);
}

export function isRec(v: unknown): v is Rec {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

export function asRec(v: unknown, what: string): Rec {
  if (!isRec(v)) bad(what);
  return v;
}

// Go marshals nil slices as null; the engine omits empty lists.
export function asArr(v: unknown, what: string): unknown[] {
  if (v === undefined || v === null) return [];
  if (!Array.isArray(v)) bad(what);
  return v;
}

export function asStr(v: unknown, what: string): string {
  if (typeof v !== "string") bad(what);
  return v;
}

export function asOptStr(v: Rec, key: string): string | undefined {
  const x = v[key];
  if (x === undefined || x === null || x === "") return undefined;
  if (typeof x !== "string") bad(key);
  return x;
}

export function asNum(v: unknown, what: string): number {
  if (typeof v !== "number" || !Number.isFinite(v)) bad(what);
  return v;
}

export function asOptNum(v: Rec, key: string): number | undefined {
  const x = v[key];
  if (x === undefined || x === null || x === 0) return undefined;
  if (typeof x !== "number" || !Number.isFinite(x)) bad(key);
  return x;
}

export function asBool(v: unknown, what: string): boolean {
  if (typeof v !== "boolean") bad(what);
  return v;
}

export function asRecOpt(v: Rec, key: string): Record<string, unknown> {
  const x = v[key];
  if (x === undefined || x === null) return {};
  return asRec(x, key);
}

const CONN_STATES: ConnState[] = ["idle", "connecting", "connected", "reconnecting", "error"];
const TUNNEL_STATES: TunnelState[] = ["off", "pending", "listening", "failed"];
const TUNNEL_TYPES: TunnelType[] = ["local", "socks5"];
const AUTH_TYPES: AuthType[] = ["password", "key"];
const LEVELS: LogLevel[] = ["debug", "info", "warn", "error"];

function oneOf<T extends string>(v: unknown, allowed: T[], what: string): T {
  const s = asStr(v, what);
  if (!(allowed as string[]).includes(s)) bad(what);
  return s as T;
}

export function parseKeepAlive(v: unknown): KeepAlive {
  const r = asRec(v, "keepAlive");
  return {
    intervalSec: asNum(r.intervalSec, "keepAlive.intervalSec"),
    timeoutSec: asNum(r.timeoutSec, "keepAlive.timeoutSec"),
    maxMissed: asNum(r.maxMissed, "keepAlive.maxMissed"),
  };
}

export function parseTunnel(v: unknown): Tunnel {
  const r = asRec(v, "tunnel");
  return {
    id: asStr(r.id, "tunnel.id"),
    name: asStr(r.name, "tunnel.name"),
    type: oneOf(r.type, TUNNEL_TYPES, "tunnel.type"),
    listenAddr: asStr(r.listenAddr, "tunnel.listenAddr"),
    listenPort: asNum(r.listenPort, "tunnel.listenPort"),
    destHost: asOptStr(r, "destHost"),
    destPort: asOptNum(r, "destPort"),
    enabled: asBool(r.enabled, "tunnel.enabled"),
  };
}

export function parseServer(v: unknown): Server {
  const r = asRec(v, "server");
  return {
    id: asStr(r.id, "server.id"),
    name: asStr(r.name, "server.name"),
    host: asStr(r.host, "server.host"),
    port: asNum(r.port, "server.port"),
    user: asStr(r.user, "server.user"),
    authType: oneOf(r.authType, AUTH_TYPES, "server.authType"),
    password: asOptStr(r, "password"),
    privateKey: asOptStr(r, "privateKey"),
    keyPassphrase: asOptStr(r, "keyPassphrase"),
    hostKey: asOptStr(r, "hostKey"),
    keyType: asOptStr(r, "keyType"),
    keepAlive: parseKeepAlive(r.keepAlive),
    tunnels: asArr(r.tunnels, "server.tunnels").map(parseTunnel),
  };
}

export function parseSettings(v: unknown): Settings {
  const r = asRec(v, "settings");
  const lang = asStr(r.lang, "settings.lang");
  const theme = asStr(r.theme, "settings.theme");
  return {
    autoConnect: asBool(r.autoConnect, "settings.autoConnect"),
    lang: lang === "en" ? "en" : "zh",
    theme: theme === "light" || theme === "dark" ? theme : "system",
    platform: asRecOpt(r, "platform"),
  };
}

export function parseConfig(v: unknown): Config {
  const r = asRec(v, "config");
  return {
    version: asNum(r.version, "config.version"),
    servers: asArr(r.servers, "config.servers").map(parseServer),
    settings: parseSettings(r.settings),
  };
}

export function parseStatusError(v: unknown): StatusError {
  const r = asRec(v, "lastError");
  return {
    kind: oneOf(r.kind, ["network", "auth", "config", "hostkey", "hostkey_mismatch"], "lastError.kind"),
    message: asStr(r.message, "lastError.message"),
    fingerprint: asOptStr(r, "fingerprint"),
    keyType: asOptStr(r, "keyType"),
  };
}

export function parseServerStatus(v: unknown): ServerStatus {
  const r = asRec(v, "serverStatus");
  const lastError = r.lastError === undefined || r.lastError === null ? null : parseStatusError(r.lastError);
  return {
    id: asStr(r.id, "serverStatus.id"),
    state: oneOf(r.state, CONN_STATES, "serverStatus.state"),
    attempt: asNum(r.attempt, "serverStatus.attempt"),
    retryAt: asOptNum(r, "retryAt"),
    lastError,
    rttMs: asNum(r.rttMs, "serverStatus.rttMs"),
    connectedSince: asOptNum(r, "connectedSince"),
  };
}

export function parseTunnelStatus(v: unknown): TunnelStatus {
  const r = asRec(v, "tunnelStatus");
  const err = asOptStr(r, "error");
  return {
    id: asStr(r.id, "tunnelStatus.id"),
    serverId: asStr(r.serverId, "tunnelStatus.serverId"),
    state: oneOf(r.state, TUNNEL_STATES, "tunnelStatus.state"),
    error: err,
    active: asNum(r.active, "tunnelStatus.active"),
    bytesUp: asNum(r.bytesUp, "tunnelStatus.bytesUp"),
    bytesDown: asNum(r.bytesDown, "tunnelStatus.bytesDown"),
  };
}

export function parseState(v: unknown): EngineState {
  const r = asRec(v, "state");
  return {
    now: asNum(r.now, "state.now"),
    servers: asArr(r.servers, "state.servers").map(parseServerStatus),
    tunnels: asArr(r.tunnels, "state.tunnels").map(parseTunnelStatus),
  };
}

export function parseLogEntry(v: unknown): LogEntry {
  const r = asRec(v, "logEntry");
  return {
    seq: asNum(r.seq, "logEntry.seq"),
    time: asNum(r.time, "logEntry.time"),
    level: oneOf(r.level, LEVELS, "logEntry.level"),
    serverId: asOptStr(r, "serverId"),
    tunnelId: asOptStr(r, "tunnelId"),
    message: asStr(r.message, "logEntry.message"),
  };
}

export function parseLogsPage(v: unknown): LogsPage {
  const r = asRec(v, "logsPage");
  return {
    entries: asArr(r.entries, "logsPage.entries").map(parseLogEntry),
    lastSeq: asNum(r.lastSeq, "logsPage.lastSeq"),
  };
}

export function parsePlatformInfo(v: unknown): PlatformInfo {
  const r = asRec(v, "platformInfo");
  return {
    id: asStr(r.id, "platformInfo.id"),
    name: asStr(r.name, "platformInfo.name"),
    version: asStr(r.version, "platformInfo.version"),
    features: asArr(r.features, "platformInfo.features").map((f) => asStr(f, "platformInfo.features[]")),
    settings: asRecOpt(r, "settings"),
  };
}

// A cancelled picker is a null result.
export function parseKeyFile(v: unknown): KeyFile | null {
  if (v === undefined || v === null) return null;
  const r = asRec(v, "keyFile");
  return { path: asStr(r.path, "keyFile.path"), content: asStr(r.content, "keyFile.content") };
}

export function parseKeyCheck(v: unknown): KeyCheck {
  const r = asRec(v, "keyCheck");
  return { type: asStr(r.type, "keyCheck.type") };
}

// Events arrive as {type, data}; config events carry null data.
export function parseEvent(v: unknown): EngineEvent {
  const r = asRec(v, "event");
  const type = asStr(r.type, "event.type");
  switch (type) {
    case "state":
      return { type: "state", data: parseState(r.data) };
    case "log":
      return { type: "log", data: parseLogEntry(r.data) };
    case "config":
      return { type: "config", data: null };
    default:
      bad("event.type");
  }
}
