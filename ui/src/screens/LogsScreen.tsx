// 日志 screen: filterable, auto-scrolling log viewer with export and clear.

import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { Download, Trash2 } from "lucide-react";
import { t } from "../i18n";
import { fmtTime } from "../format";
import { clearLogs, useApp } from "../store";
import type { LogLevel, LogEntry } from "../api/types";
import { ConfirmDialog } from "../components/Modal";
import { Switch } from "../components/ui";

const LEVELS: LogLevel[] = ["debug", "info", "warn", "error"];

const levelBadge: Record<LogLevel, string> = {
  debug: "bg-zinc-200 text-zinc-600 dark:bg-zinc-700 dark:text-zinc-300",
  info: "bg-sky-100 text-sky-700 dark:bg-sky-900/60 dark:text-sky-300",
  warn: "bg-amber-100 text-amber-700 dark:bg-amber-900/60 dark:text-amber-300",
  error: "bg-red-100 text-red-700 dark:bg-red-900/60 dark:text-red-300",
};

function levelLabel(level: LogLevel): string {
  return t(`logs.${level}`);
}

export function LogsScreen() {
  const { config, logs } = useApp();
  const [serverId, setServerId] = useState<string>("all");
  const [level, setLevel] = useState<LogLevel | "all">("all");
  const [autoScroll, setAutoScroll] = useState(true);
  const [confirming, setConfirming] = useState(false);
  const listRef = useRef<HTMLDivElement>(null);

  const serverNames = useMemo(() => {
    const m = new Map<string, string>();
    for (const s of config?.servers ?? []) m.set(s.id, s.name || s.host);
    return m;
  }, [config]);

  const filtered = logs.filter(
    (e) => (serverId === "all" || e.serverId === serverId) && (level === "all" || e.level === level),
  );

  useLayoutEffect(() => {
    if (autoScroll && listRef.current) {
      listRef.current.scrollTop = listRef.current.scrollHeight;
    }
  }, [filtered.length, autoScroll]);

  const exportLogs = () => {
    const lines = filtered.map((e) => {
      const server = e.serverId ? (serverNames.get(e.serverId) ?? e.serverId) : "";
      const prefix = server ? ` [${server}]` : "";
      return `${fmtTime(e.time)} [${e.level}]${prefix} ${e.message}`;
    });
    const blob = new Blob([lines.join("\n") + "\n"], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "ssh-tunnel-log.txt";
    a.click();
    URL.revokeObjectURL(url);
  };

  return (
    <div className="flex h-[calc(100dvh-11rem)] min-h-72 flex-col sm:h-[calc(100dvh-9rem)]">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <select
          className="input w-auto max-w-40 text-xs"
          aria-label={t("logs.serverAll")}
          value={serverId}
          onChange={(e) => setServerId(e.target.value)}
        >
          <option value="all">{t("logs.serverAll")}</option>
          {(config?.servers ?? []).map((s) => (
            <option key={s.id} value={s.id}>
              {s.name || s.host}
            </option>
          ))}
        </select>
        <select
          className="input w-auto text-xs"
          aria-label={t("logs.levelAll")}
          value={level}
          onChange={(e) => setLevel(e.target.value as LogLevel | "all")}
        >
          <option value="all">{t("logs.levelAll")}</option>
          {LEVELS.map((l) => (
            <option key={l} value={l}>
              {levelLabel(l)}
            </option>
          ))}
        </select>
        <label className="flex cursor-pointer items-center gap-1.5 text-xs text-zinc-600 dark:text-zinc-300">
          <Switch checked={autoScroll} onChange={setAutoScroll} label={t("logs.autoScroll")} />
          {t("logs.autoScroll")}
        </label>
        <div className="ml-auto flex gap-2">
          <button type="button" className="btn text-xs" onClick={() => setConfirming(true)}>
            <Trash2 size={14} aria-hidden />
            {t("logs.clear")}
          </button>
          <button type="button" className="btn text-xs" onClick={exportLogs}>
            <Download size={14} aria-hidden />
            {t("logs.export")}
          </button>
        </div>
      </div>

      <div
        ref={listRef}
        className="card flex-1 overflow-y-auto px-3 py-2"
        role="log"
        aria-label={t("tab.logs")}
      >
        {filtered.length === 0 ? (
          <p className="py-10 text-center text-sm text-zinc-400 dark:text-zinc-500">{t("logs.empty")}</p>
        ) : (
          <ol>
            {filtered.map((e) => (
              <LogRow key={e.seq} entry={e} showServer={serverId === "all"} serverName={e.serverId ? serverNames.get(e.serverId) : undefined} />
            ))}
          </ol>
        )}
      </div>

      {confirming && (
        <ConfirmDialog
          title={t("logs.clearTitle")}
          text={t("logs.clearText")}
          confirmLabel={t("logs.clear")}
          onCancel={() => setConfirming(false)}
          onConfirm={async () => {
            const ok = await clearLogs();
            if (ok) setConfirming(false);
          }}
        />
      )}
    </div>
  );
}

const LogRow = ({ entry, showServer, serverName }: { entry: LogEntry; showServer: boolean; serverName?: string }) => (
  <li className="flex gap-2 border-b border-zinc-100 py-1 text-xs last:border-b-0 dark:border-zinc-800/70">
    <span className="shrink-0 font-mono text-zinc-400 dark:text-zinc-500">{fmtTime(entry.time)}</span>
    <span className={`shrink-0 self-start rounded px-1.5 py-px font-medium ${levelBadge[entry.level]}`}>{levelLabel(entry.level)}</span>
    <span className="min-w-0 break-all text-zinc-700 dark:text-zinc-200">
      {showServer && serverName && <span className="mr-1 font-medium text-zinc-500 dark:text-zinc-400">[{serverName}]</span>}
      {entry.message}
    </span>
  </li>
);
