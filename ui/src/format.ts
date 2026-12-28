// Formatting helpers shared across screens.

/** "↑ 1.2 MB · ↓ 3.4 MB" style byte counts. */
export function fmtBytes(n: number): string {
  if (!Number.isFinite(n) || n < 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let v = n;
  let u = 0;
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024;
    u++;
  }
  const s = u === 0 || v >= 100 ? Math.round(v).toString() : v.toFixed(1);
  return `${s} ${units[u]}`;
}

/** HH:mm:ss in the local timezone, from unix milliseconds. */
export function fmtTime(ms: number): string {
  const d = new Date(ms);
  const p = (n: number) => n.toString().padStart(2, "0");
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

/** Seconds until `retryAt` (unix ms on the engine clock), clamped at 0. */
export function secondsUntil(retryAt: number, clockSkew: number): number {
  const nowEngine = Date.now() - clockSkew;
  return Math.max(0, Math.ceil((retryAt - nowEngine) / 1000));
}

/** Listen address with wildcards normalized for display/links. */
export function displayHost(host: string): string {
  return host === "0.0.0.0" || host === "::" ? "127.0.0.1" : host;
}

/** "0.1.1" → "v0.1.1"; anything that is not a dotted number is shown as it is. */
export function formatVersion(version: string): string {
  return /^\d+(\.\d+)+/.test(version) ? `v${version}` : version;
}
