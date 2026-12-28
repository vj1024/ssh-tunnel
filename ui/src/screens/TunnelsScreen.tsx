// 隧道 screen: one card per server with live state, banners and tunnel rows.

import { useState } from "react";
import {
  ArrowUp,
  ArrowDown,
  Copy,
  Check,
  Globe,
  Loader2,
  Plus,
  Radio,
} from "lucide-react";
import { client } from "../api/client";
import { displayHost, fmtBytes, secondsUntil } from "../format";
import { t } from "../i18n";
import { useNow } from "../hooks";
import { runAction, useApp } from "../store";
import type { Server, ServerStatus, Tunnel, TunnelStatus } from "../api/types";
import { DropdownMenu, StatusDot, Switch, stateLabel, stateTone, tunnelTone } from "../components/ui";

interface Props {
  onEditServer: (server: Server) => void;
  onAddServer: () => void;
  onAddTunnel: (server: Server) => void;
  onDeleteServer: (server: Server) => void;
}

export function TunnelsScreen({ onEditServer, onAddServer, onAddTunnel, onDeleteServer }: Props) {
  const { config, state } = useApp();
  if (!config) return null;
  if (config.servers.length === 0) return <EmptyState onAdd={onAddServer} />;
  const statusById = new Map(state?.servers.map((s) => [s.id, s]) ?? []);
  const tunnelById = new Map(state?.tunnels.map((tn) => [tn.id, tn]) ?? []);
  return (
    <div className="flex flex-col gap-4">
      {config.servers.map((server) => (
        <ServerCard
          key={server.id}
          server={server}
          status={statusById.get(server.id)}
          tunnelStatuses={server.tunnels.map((tn) => [tn, tunnelById.get(tn.id)] as const)}
          onEdit={() => onEditServer(server)}
          onAddTunnel={() => onAddTunnel(server)}
          onDelete={() => onDeleteServer(server)}
        />
      ))}
    </div>
  );
}

function EmptyState({ onAdd }: { onAdd: () => void }) {
  return (
    <div className="card flex flex-col items-center gap-4 px-6 py-14 text-center">
      <Radio size={36} className="text-sky-500" aria-hidden />
      <p className="max-w-sm text-sm leading-relaxed text-zinc-500 dark:text-zinc-400">{t("empty.desc")}</p>
      <button type="button" className="btn btn-primary" onClick={onAdd}>
        <Plus size={16} aria-hidden />
        {t("empty.add")}
      </button>
    </div>
  );
}

function ServerCard({
  server,
  status,
  tunnelStatuses,
  onEdit,
  onAddTunnel,
  onDelete,
}: {
  server: Server;
  status?: ServerStatus;
  tunnelStatuses: readonly [Tunnel, TunnelStatus | undefined][];
  onEdit: () => void;
  onAddTunnel: () => void;
  onDelete: () => void;
}) {
  const { platform } = useApp();
  const st = status?.state ?? "idle";
  const lastError = status?.lastError ?? null;
  const name = server.name || t("server.nameFallback");

  return (
    <section className="card overflow-hidden" aria-label={name}>
      <ServerHeader server={server} name={name} status={status} onEdit={onEdit} onDelete={onDelete} />

      {st === "reconnecting" && lastError && (
        <p className="border-t border-zinc-200 bg-zinc-50 px-4 py-1.5 text-xs text-zinc-500 dark:border-zinc-800 dark:bg-zinc-800/50 dark:text-zinc-400">
          {lastError.message}
        </p>
      )}
      {st === "error" && lastError && (
        <ErrorBanner server={server} lastError={lastError} onEdit={onEdit} />
      )}

      {server.tunnels.length > 0 && (
        <ul className="divide-y divide-zinc-100 border-t border-zinc-200 dark:divide-zinc-800 dark:border-zinc-800">
          {tunnelStatuses.map(([tun, ts]) => (
            <TunnelRow
              key={tun.id}
              tunnel={tun}
              status={ts}
              serverState={st}
              openUrlAvailable={platform?.features.includes("openUrl") ?? false}
            />
          ))}
        </ul>
      )}

      <div className="px-4 py-2.5">
        <button type="button" className="btn btn-ghost text-sky-600 dark:text-sky-400" onClick={onAddTunnel}>
          <Plus size={15} aria-hidden />
          {t("tunnel.add")}
        </button>
      </div>
    </section>
  );
}

function ServerHeader({
  server,
  name,
  status,
  onEdit,
  onDelete,
}: {
  server: Server;
  name: string;
  status?: ServerStatus;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const st = status?.state ?? "idle";
  const { tone, pulse } = stateTone(st);
  const rtt = status?.rttMs ?? 0;
  // "Retry now" probes a live session on the engine side, which can take up
  // to a keepalive timeout; show that the check is running.
  const [checking, setChecking] = useState(false);
  const retryNow = async () => {
    setChecking(true);
    try {
      await runAction(() => client.serverRetry(server.id));
    } finally {
      setChecking(false);
    }
  };
  return (
    <div className="flex items-start gap-2.5 px-4 py-3">
      <span className="mt-1.5">
        <StatusDot tone={tone} pulse={pulse} />
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
          <h3 className="truncate font-semibold">{name}</h3>
          <span className="text-xs text-zinc-400 dark:text-zinc-500">{stateLabel(st)}</span>
        </div>
        <p className="truncate font-mono text-xs text-zinc-500 dark:text-zinc-400">
          {server.user}@{server.host}:{server.port}
        </p>
        {st === "reconnecting" && status?.retryAt && <RetryCountdown retryAt={status.retryAt} attempt={status.attempt} />}
      </div>
      <div className="flex items-center gap-1">
        {checking && (
          <span className="chip">
            <Loader2 size={12} className="animate-spin" aria-hidden />
            {t("server.checking")}
          </span>
        )}
        {rtt > 0 && <span className="chip">{rtt} ms</span>}
        <DropdownMenu
          ariaLabel={t("server.more")}
          items={[
            { label: t("server.edit"), onSelect: onEdit },
            { label: t("server.retryNow"), onSelect: () => void retryNow() },
            { label: t("server.delete"), danger: true, onSelect: onDelete },
          ]}
        />
      </div>
    </div>
  );
}

function RetryCountdown({ retryAt, attempt }: { retryAt: number; attempt: number }) {
  useNow(1000);
  const { clockSkew } = useApp();
  const sec = secondsUntil(retryAt, clockSkew);
  return (
    <p className="mt-0.5 text-xs text-amber-600 dark:text-amber-400">
      {t("server.retryIn", { sec, n: attempt })}
    </p>
  );
}

function ErrorBanner({
  server,
  lastError,
  onEdit,
}: {
  server: Server;
  lastError: NonNullable<ServerStatus["lastError"]>;
  onEdit: () => void;
}) {
  const [dismissedFp, setDismissedFp] = useState<string | null>(null);
  const retry = () => void runAction(() => client.serverRetry(server.id));

  if (lastError.kind === "hostkey" || lastError.kind === "hostkey_mismatch") {
    const mismatch = lastError.kind === "hostkey_mismatch";
    if (dismissedFp === lastError.fingerprint) return null;
    return (
      <div
        className={`border-t px-4 py-3 ${
          mismatch
            ? "border-red-200 bg-red-50 dark:border-red-900/60 dark:bg-red-950/40"
            : "border-amber-200 bg-amber-50 dark:border-amber-900/60 dark:bg-amber-950/40"
        }`}
      >
        <p className={`text-sm font-medium ${mismatch ? "text-red-700 dark:text-red-300" : "text-amber-800 dark:text-amber-200"}`}>
          {mismatch ? t("hostkey.mismatch") : t("hostkey.title")}
        </p>
        <p className="mt-1 break-all font-mono text-xs text-zinc-600 dark:text-zinc-300">
          {lastError.fingerprint}
          {lastError.keyType ? ` · ${lastError.keyType}` : ""}
        </p>
        <div className="mt-2 flex flex-wrap gap-2">
          <button
            type="button"
            className={`btn ${mismatch ? "btn-danger" : "btn-primary"}`}
            onClick={() => void runAction(() => client.hostkeyConfirm(server.id, lastError.fingerprint ?? ""))}
          >
            {mismatch ? t("hostkey.update") : t("hostkey.trust")}
          </button>
          <button type="button" className="btn" onClick={() => setDismissedFp(lastError.fingerprint ?? "")}>
            {t("common.cancel")}
          </button>
        </div>
      </div>
    );
  }

  // auth / config / network
  return (
    <div className="border-t border-zinc-200 bg-zinc-50 px-4 py-3 dark:border-zinc-800 dark:bg-zinc-800/50">
      <p className="break-all text-sm text-zinc-700 dark:text-zinc-200">{lastError.message}</p>
      <div className="mt-2 flex flex-wrap gap-2">
        <button type="button" className="btn" onClick={onEdit}>
          {t("common.edit")}
        </button>
        <button type="button" className="btn btn-primary" onClick={retry}>
          {t("common.retry")}
        </button>
      </div>
    </div>
  );
}

function TunnelRow({
  tunnel,
  status,
  serverState,
  openUrlAvailable,
}: {
  tunnel: Tunnel;
  status?: TunnelStatus;
  /** State of the owning server's session, which decides what the dot means. */
  serverState: string;
  openUrlAvailable: boolean;
}) {
  const { tone, pulse } = tunnelTone(status?.state ?? "off", serverState);
  const [copied, setCopied] = useState(false);
  const title = tunnel.name || (tunnel.type === "socks5" ? t("tunnel.socks5") : t("tunnel.local"));
  const listen = `${displayHost(tunnel.listenAddr)}:${tunnel.listenPort}`;
  const address =
    tunnel.type === "socks5"
      ? `SOCKS5 ${listen}`
      : `${listen} → ${displayHost(tunnel.destHost ?? "127.0.0.1")}:${tunnel.destPort ?? 0}`;

  const canOpen = openUrlAvailable && status?.state === "listening" && tunnel.type === "local";
  const active = status?.active ?? 0;

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(listen);
    } catch {
      // Clipboard may be unavailable (HTTP without HTTPS): select-free fallback.
      const ta = document.createElement("textarea");
      ta.value = listen;
      document.body.appendChild(ta);
      ta.select();
      document.execCommand("copy");
      ta.remove();
    }
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  };

  return (
    <li className="flex items-center gap-3 px-4 py-2.5">
      <span className="mt-0.5">
        <StatusDot tone={tone} pulse={pulse} />
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-baseline gap-x-2">
          <span className="truncate text-sm font-medium">{title}</span>
          {status?.state === "failed" && (
            <span className="text-xs font-medium text-red-600 dark:text-red-400">{t("tunnel.failed")}</span>
          )}
        </div>
        <p className="truncate font-mono text-xs text-zinc-500 dark:text-zinc-400">{address}</p>
        {status?.state === "failed" && status.error && (
          <p className="truncate text-xs text-red-600 dark:text-red-400">{status.error}</p>
        )}
        {status && status.state !== "off" && (status.bytesUp > 0 || status.bytesDown > 0 || active > 0) && (
          <p className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">
            <ArrowUp size={11} className="mr-0.5 inline align-[-1px]" aria-hidden />
            {fmtBytes(status.bytesUp)}
            {" · "}
            <ArrowDown size={11} className="mr-0.5 inline align-[-1px]" aria-hidden />
            {fmtBytes(status.bytesDown)}
            {active > 0 && <span> · {t("tunnel.active", { n: active })}</span>}
          </p>
        )}
      </div>
      <div className="flex shrink-0 items-center gap-1">
        {canOpen && (
          <button
            type="button"
            className="btn btn-ghost h-8 w-8 p-0"
            aria-label={t("common.open")}
            title={t("common.open")}
            onClick={() =>
              void runAction(() => client.platformOpenUrl(`http://${displayHost(tunnel.listenAddr)}:${tunnel.listenPort}`))
            }
          >
            <Globe size={16} />
          </button>
        )}
        <button type="button" className="btn btn-ghost h-8 w-8 p-0" aria-label={t("common.copy")} title={t("common.copy")} onClick={() => void copy()}>
          {copied ? <Check size={16} className="text-emerald-500" /> : <Copy size={16} />}
        </button>
        <Switch
          checked={tunnel.enabled}
          label={t("editor.enabled")}
          onChange={(v) => void runAction(() => client.tunnelSetEnabled(tunnel.id, v))}
        />
      </div>
    </li>
  );
}
