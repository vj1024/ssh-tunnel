// One Transport interface, three implementations picked at runtime:
//  - Wails (Windows tray app): window._wails + @wailsio/runtime
//  - Android (WebView JS bridge): window.AndroidBridge / window.__sshTunnel
//  - HTTP (headless server + development): POST /api/call + SSE /api/events

import { ApiError } from "./errors";
import { isRec, parseEvent } from "./validate";
import type { EngineEvent } from "./types";

export interface Transport {
  call<T = unknown>(method: string, params?: unknown): Promise<T>;
  /** Returns an unsubscribe function. */
  onEvent(cb: (ev: EngineEvent) => void): () => void;
  /** Only reported by transports that can disconnect (HTTP). */
  onConnectionChange?(cb: (up: boolean) => void): () => void;
}

const CALL_TIMEOUT_MS = 20_000;

export function toApiError(e: unknown): ApiError {
  if (e instanceof ApiError) return e;
  // Wails marshals bound-method errors onto err.cause.
  const cause = (e as { cause?: unknown } | undefined)?.cause;
  if (isRec(cause) && typeof cause.code === "string" && typeof cause.message === "string") {
    return new ApiError(cause.code, cause.message);
  }
  const msg = e instanceof Error ? e.message : String(e);
  return new ApiError("call_failed", msg || "调用失败");
}

/* ------------------------------------------------------------------ Wails */

const WAILS_CALL_ID = "github.com/vj1024/ssh-tunnel/internal/winshell.Shell.Call";
const WAILS_EVENT_NAME = "engine:event";

async function wailsTransport(): Promise<Transport> {
  const rt = await import("@wailsio/runtime");
  return {
    async call<T>(method: string, params?: unknown): Promise<T> {
      try {
        // The Go method (winshell.Shell.Call) returns a JSON string result.
        // v3.1.0 resolves methods by name: Call.ByName("pkg.Struct.Method", ...args).
        const res = await rt.Call.ByName(WAILS_CALL_ID, method, JSON.stringify(params ?? {}));
        if (typeof res === "string") {
          return (res === "" ? null : JSON.parse(res)) as T;
        }
        return res as T;
      } catch (e) {
        throw toApiError(e);
      }
    },
    onEvent(cb) {
      return rt.Events.On(WAILS_EVENT_NAME, (ev) => {
        try {
          // The shell emits the EngineEvent JSON as the event payload.
          const raw = typeof ev.data === "string" ? JSON.parse(ev.data) : ev.data;
          cb(parseEvent(raw));
        } catch {
          // Malformed events are dropped; state catches up on the next snapshot.
        }
      });
    },
  };
}

/* ---------------------------------------------------------------- Android */

interface AndroidBridgeHost {
  call(method: string, paramsJson: string, callbackId: string): void;
}

interface AndroidResult {
  onResult(callbackId: string, ok: boolean, payload: string): void;
  onEvent(eventJson: string): void;
}

declare global {
  interface Window {
    _wails?: unknown;
    AndroidBridge?: AndroidBridgeHost;
    __sshTunnel?: AndroidResult;
  }
}

let bridgeSeq = 0;

function androidTransport(): Transport {
  const pending = new Map<string, { resolve: (v: unknown) => void; reject: (e: ApiError) => void; timer: number }>();
  const listeners = new Set<(ev: EngineEvent) => void>();

  // The Kotlin side invokes these on the JS object it was given at startup.
  window.__sshTunnel = {
    onResult(callbackId, ok, payload) {
      const p = pending.get(callbackId);
      if (!p) return;
      clearTimeout(p.timer);
      pending.delete(callbackId);
      if (ok) {
        try {
          p.resolve(payload === "" ? null : JSON.parse(payload));
        } catch {
          p.resolve(payload);
        }
      } else {
        // Payload is the error message; tolerate a structured {code,message}.
        let code = "error";
        let message = payload;
        try {
          const parsed: unknown = JSON.parse(payload);
          if (isRec(parsed) && typeof parsed.code === "string" && typeof parsed.message === "string") {
            code = parsed.code;
            message = parsed.message;
          }
        } catch {
          // plain message
        }
        p.reject(new ApiError(code, message));
      }
    },
    onEvent(eventJson) {
      try {
        const ev = parseEvent(JSON.parse(eventJson));
        for (const l of listeners) l(ev);
      } catch {
        // ignore malformed
      }
    },
  };

  const bridge = window.AndroidBridge;
  return {
    call<T>(method: string, params?: unknown): Promise<T> {
      if (!bridge) return Promise.reject(new ApiError("unsupported", "Android 桥未就绪"));
      return new Promise<T>((resolve, reject) => {
        const id = `c${++bridgeSeq}`;
        // The file picker stays open for as long as the user likes.
        const timeoutMs = method === "platform.importPrivateKey" ? 0 : CALL_TIMEOUT_MS;
        const timer = timeoutMs
          ? window.setTimeout(() => {
              pending.delete(id);
              reject(new ApiError("timeout", "请求超时"));
            }, timeoutMs)
          : 0;
        pending.set(id, { resolve: resolve as (v: unknown) => void, reject, timer });
        bridge.call(method, JSON.stringify(params ?? {}), id);
      });
    },
    onEvent(cb) {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
  };
}

/* ------------------------------------------------------------------- HTTP */

function httpTransport(): Transport {
  const listeners = new Set<(ev: EngineEvent) => void>();
  const connListeners = new Set<(up: boolean) => void>();
  let es: EventSource | null = null;

  async function call<T>(method: string, params?: unknown): Promise<T> {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), CALL_TIMEOUT_MS);
    try {
      const res = await fetch("/api/call", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ method, params: params ?? {} }),
        signal: ctrl.signal,
      });
      const ct = res.headers.get("Content-Type") ?? "";
      if (ct.includes("application/json")) {
        const body: unknown = await res.json();
        if (isRec(body) && body.ok === true) return body.result as T;
        const err = isRec(body) && isRec(body.error) ? body.error : {};
        const code = typeof err.code === "string" ? err.code : "internal";
        const message = typeof err.message === "string" ? err.message : `HTTP ${res.status}`;
        throw new ApiError(code, message);
      }
      throw new ApiError("network", `HTTP ${res.status} ${res.statusText}`);
    } catch (e) {
      if (e instanceof ApiError) throw e;
      if (e instanceof DOMException && e.name === "AbortError") {
        throw new ApiError("timeout", "请求超时");
      }
      throw new ApiError("network", "无法连接后端");
    } finally {
      clearTimeout(timer);
    }
  }

  function startStream() {
    es = new EventSource("/api/events");
    es.onopen = () => forConn(true);
    es.onerror = () => forConn(false); // EventSource retries on its own
    es.onmessage = (m) => {
      try {
        const ev = parseEvent(JSON.parse(m.data));
        for (const l of listeners) l(ev);
      } catch {
        // ignore malformed
      }
    };
  }

  function forConn(up: boolean) {
    for (const l of connListeners) l(up);
  }

  startStream();
  return {
    call,
    onEvent(cb) {
      listeners.add(cb);
      return () => listeners.delete(cb);
    },
    onConnectionChange(cb) {
      connListeners.add(cb);
      return () => connListeners.delete(cb);
    },
  };
}

/* ------------------------------------------------------------------ detect */

let singleton: Promise<Transport> | null = null;

async function createTransport(): Promise<Transport> {
  if (typeof window !== "undefined" && window._wails) return wailsTransport();
  if (typeof window !== "undefined" && window.AndroidBridge) return androidTransport();
  return httpTransport();
}

export function getTransport(): Promise<Transport> {
  singleton ??= createTransport();
  return singleton;
}
