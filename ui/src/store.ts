// One global store for config, runtime state, logs and platform info,
// consumed through useSyncExternalStore. Updates come from the transport's
// event stream plus the results of user-initiated calls.

import { useSyncExternalStore } from "react";
import { client } from "./api/client";
import { ApiError } from "./api/errors";
import { getTransport } from "./api/transport";
import type { Config, EngineEvent, EngineState, LogEntry, PlatformInfo, Settings } from "./api/types";
import { setLang } from "./i18n";

const LOG_MEMORY = 1000;
const LOG_CATCHUP_LIMIT = 1000;

export interface Toast {
  id: number;
  kind: "error" | "info";
  text: string;
}

export interface AppData {
  /** The backend could not be reached at startup. */
  backendError: string | null;
  config: Config | null;
  state: EngineState | null;
  platform: PlatformInfo | null;
  logs: LogEntry[];
  toasts: Toast[];
  /** Event stream status (HTTP transport only; always true elsewhere). */
  online: boolean;
  /** Date.now() - state.now, to render countdowns on the engine clock. */
  clockSkew: number;
}

let data: AppData = {
  backendError: null,
  config: null,
  state: null,
  platform: null,
  logs: [],
  toasts: [],
  online: true,
  clockSkew: 0,
};

const listeners = new Set<() => void>();

function set(patch: Partial<AppData>) {
  data = { ...data, ...patch };
  for (const l of listeners) l();
}

function subscribe(l: () => void): () => void {
  listeners.add(l);
  return () => listeners.delete(l);
}

export function useApp(): AppData {
  return useSyncExternalStore(subscribe, () => data);
}

export function getAppData(): AppData {
  return data;
}

/* ----------------------------------------------------------------- toasts */

let toastSeq = 0;

export function notify(text: string, kind: Toast["kind"] = "error") {
  const id = ++toastSeq;
  set({ toasts: [...data.toasts, { id, kind, text }] });
  setTimeout(() => {
    set({ toasts: data.toasts.filter((t) => t.id !== id) });
  }, 4500);
}

export function notifyError(e: unknown) {
  notify(e instanceof ApiError || e instanceof Error ? e.message : String(e));
}

export function dismissToast(id: number) {
  set({ toasts: data.toasts.filter((t) => t.id !== id) });
}

/* ----------------------------------------------------------------- events */

function applyConfig(cfg: Config) {
  setLang(cfg.settings.lang);
  set({ config: cfg, backendError: null });
}

function applyState(st: EngineState) {
  set({ state: st, clockSkew: Date.now() - st.now });
}

let logSeq = 0;
let catchupTimer: number | null = null;

function setLogs(entries: LogEntry[]) {
  set({ logs: entries.slice(-LOG_MEMORY) });
}

function appendLog(entry: LogEntry) {
  if (entry.seq <= logSeq) return;
  if (logSeq > 0 && entry.seq > logSeq + 1) scheduleLogCatchup();
  logSeq = entry.seq;
  setLogs([...data.logs, entry]);
}

function scheduleLogCatchup() {
  if (catchupTimer !== null) return;
  catchupTimer = window.setTimeout(async () => {
    catchupTimer = null;
    await catchupLogs();
  }, 120);
}

async function catchupLogs() {
  try {
    const page = await client.logsGet({ afterSeq: logSeq, limit: LOG_CATCHUP_LIMIT });
    for (const e of page.entries) {
      if (e.seq > logSeq) logSeq = e.seq;
    }
    setLogs([...data.logs, ...page.entries]);
  } catch {
    // The stream retry will surface backend problems; logs are not critical.
  }
}

function handleEvent(ev: EngineEvent) {
  switch (ev.type) {
    case "state":
      applyState(ev.data);
      break;
    case "log":
      appendLog(ev.data);
      break;
    case "config":
      client
        .configGet()
        .then(applyConfig)
        .catch(() => {});
      break;
  }
}

/* ------------------------------------------------------------------- boot */

let started = false;

export function initApp(): void {
  if (started) return;
  started = true;

  getTransport()
    .then((t) => {
      t.onEvent(handleEvent);
      // On stream (re)connect: refresh state and catch up on missed logs.
      t.onConnectionChange?.((up) => {
        if (up) {
          if (data.state !== null) {
            client.stateGet().then(applyState).catch(() => {});
            if (logSeq > 0) void catchupLogs();
            client.configGet().then(applyConfig).catch(() => {});
          }
        }
        set({ online: up });
      });
      return boot();
    })
    .catch((e) => {
      set({ backendError: e instanceof Error ? e.message : String(e) });
    });
}

async function boot() {
  try {
    const [cfg, st] = await Promise.all([client.configGet(), client.stateGet()]);
    applyConfig(cfg);
    applyState(st);
    // Shell info is nice to have; a missing handler must not block the UI.
    client.platformGet().then((p) => set({ platform: p })).catch(() => {});
    const page = await client.logsGet({ limit: 500 });
    logSeq = page.lastSeq;
    setLogs(page.entries);
  } catch (e) {
    set({ backendError: e instanceof Error ? e.message : String(e) });
  }
}

export function retryBoot(): void {
  set({ backendError: null });
  void boot();
}

/** Clears the engine ring buffer and the in-memory copy. */
export async function clearLogs(): Promise<boolean> {
  try {
    await client.logsClear();
    set({ logs: [] });
    return true;
  } catch (e) {
    notifyError(e);
    return false;
  }
}

/* --------------------------------------------------------------- settings */

/** Saves settings merged over the current ones, so unrelated keys survive. */
export async function updateSettings(mutate: (s: Settings) => Settings): Promise<void> {
  const cur = data.config?.settings;
  if (!cur) return;
  try {
    const saved = await client.settingsSave(mutate(cur));
    const cfg = data.config;
    if (cfg) applyConfig({ ...cfg, settings: saved });
  } catch (e) {
    notifyError(e);
  }
}

/* -------------------------------------------------------------- mutations */

export async function runAction(fn: () => Promise<unknown>): Promise<boolean> {
  try {
    await fn();
    return true;
  } catch (e) {
    notifyError(e);
    return false;
  }
}
