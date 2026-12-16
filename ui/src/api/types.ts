// Mirrors the JSON shapes of the Go engine (engine/*.go). Field names are
// camelCase as tagged in Go; do not invent fields the engine does not send.

export type TunnelType = "local" | "socks5";
export type AuthType = "password" | "key";
export type Lang = "zh" | "en";
export type Theme = "system" | "light" | "dark";

// engine/conn.go ConnState
export type ConnState = "idle" | "connecting" | "connected" | "reconnecting" | "error";
// engine/dial.go ErrorKind
export type ErrorKind = "network" | "auth" | "config" | "hostkey" | "hostkey_mismatch";
// engine/forward.go tunnel runtime states
export type TunnelState = "off" | "pending" | "listening" | "failed";
// engine/log.go levels
export type LogLevel = "debug" | "info" | "warn" | "error";

export interface KeepAlive {
  intervalSec: number;
  timeoutSec: number;
  maxMissed: number;
}

export interface Tunnel {
  id: string;
  name: string;
  type: TunnelType;
  listenAddr: string;
  listenPort: number;
  destHost?: string;
  destPort?: number;
  enabled: boolean;
}

export interface Server {
  id: string;
  name: string;
  host: string;
  port: number;
  user: string;
  authType: AuthType;
  password?: string;
  privateKey?: string;
  keyPassphrase?: string;
  /** Pinned host key fingerprint ("SHA256:…"); empty until confirmed. */
  hostKey?: string;
  keyType?: string;
  keepAlive: KeepAlive;
  tunnels: Tunnel[];
}

export interface Settings {
  autoConnect: boolean;
  lang: Lang;
  theme: Theme;
  /** Shell specific keys (autostart, closeToTray, stableMode). */
  platform: Record<string, unknown>;
}

export interface Config {
  version: number;
  servers: Server[];
  settings: Settings;
}

// engine/conn.go StatusError
export interface StatusError {
  kind: ErrorKind;
  message: string;
  fingerprint?: string;
  keyType?: string;
}

export interface ServerStatus {
  id: string;
  state: ConnState;
  attempt: number;
  /** Unix ms of the next automatic attempt, while reconnecting. */
  retryAt?: number;
  lastError?: StatusError | null;
  /** Keepalive round trip in ms, 0 if unknown. */
  rttMs: number;
  connectedSince?: number;
}

export interface TunnelStatus {
  id: string;
  serverId: string;
  state: TunnelState;
  error?: string;
  active: number;
  bytesUp: number;
  bytesDown: number;
}

export interface EngineState {
  /** Unix ms on the engine clock, for countdowns. */
  now: number;
  servers: ServerStatus[];
  tunnels: TunnelStatus[];
}

export interface LogEntry {
  seq: number;
  time: number;
  level: LogLevel;
  serverId?: string;
  tunnelId?: string;
  message: string;
}

export interface LogsPage {
  entries: LogEntry[];
  lastSeq: number;
}

// internal/platform/platform.go Info
export interface PlatformInfo {
  id: string; // "windows" | "android" | "headless" | …
  name: string;
  version: string;
  features: string[];
  settings: Record<string, unknown>;
}

// internal/platform/keyfile.go KeyFile: a private key file the user picked.
export interface KeyFile {
  path: string; // where it came from; a name when the platform only knows that
  content: string;
}

// Result of key.check: the key parses and is of this type.
export interface KeyCheck {
  type: string;
}

// engine/errors.go APIError
export interface APIErrorShape {
  code: string;
  message: string;
}

// engine/event.go Event: state snapshots, log lines, config-change signals.
export type EngineEvent =
  | { type: "state"; data: EngineState }
  | { type: "log"; data: LogEntry }
  | { type: "config"; data: null };
