// App shell: boot gate, header with summary and tabs, screen switching,
// theme/language effects, and the shared dialogs.

import { useEffect, useState } from "react";
import { Loader2, Network, ScrollText, Settings as SettingsIcon } from "lucide-react";
import { initApp, retryBoot, runAction, useApp } from "./store";
import { t } from "./i18n";
import { useMediaQuery } from "./hooks";
import { client } from "./api/client";
import type { Server, Theme } from "./api/types";
import { Toasts } from "./components/ui";
import { ConfirmDialog } from "./components/Modal";
import { formatVersion } from "./format";
import { TunnelsScreen } from "./screens/TunnelsScreen";
import { LogsScreen } from "./screens/LogsScreen";
import { SettingsScreen } from "./screens/SettingsScreen";
import { ServerEditor, type EditorRequest } from "./screens/ServerEditor";

type Tab = "tunnels" | "logs" | "settings";

const TABS: { id: Tab; labelKey: string; icon: typeof Network }[] = [
  { id: "tunnels", labelKey: "tab.tunnels", icon: Network },
  { id: "logs", labelKey: "tab.logs", icon: ScrollText },
  { id: "settings", labelKey: "tab.settings", icon: SettingsIcon },
];

export default function App() {
  const app = useApp();
  const [tab, setTab] = useState<Tab>("tunnels");
  const [editor, setEditor] = useState<EditorRequest | null>(null);
  const [toDelete, setToDelete] = useState<Server | null>(null);

  useEffect(() => {
    initApp();
  }, []);

  useTheme(app.config?.settings.theme ?? "system");
  useEffect(() => {
    document.documentElement.lang = app.config?.settings.lang === "en" ? "en" : "zh-CN";
  }, [app.config?.settings.lang]);

  const wide = useMediaQuery("(min-width: 640px)");
  const booted = app.config !== null && app.state !== null;
  const connected = app.state?.servers.filter((s) => s.state === "connected").length ?? 0;
  const total = app.config?.servers.length ?? 0;
  const editingName = toDelete ? toDelete.name || t("server.nameFallback") : "";

  if (!booted) {
    return (
      <BootGate
        error={app.backendError}
        onRetry={() => {
          retryBoot();
          // Also restart the transport-level boot (event wiring is idempotent).
        }}
      />
    );
  }

  return (
    <div className="mx-auto flex min-h-dvh w-full max-w-[960px] flex-col">
      <header className="sticky top-0 z-40 border-b border-zinc-200 bg-zinc-100/95 backdrop-blur dark:border-zinc-800 dark:bg-zinc-950/95">
        <div className="flex items-center gap-2 px-4 py-3">
          <Network size={18} className="text-sky-600 dark:text-sky-400" aria-hidden />
          <h1 className="text-base font-bold">SSH Tunnel</h1>
          {/* So that a window can be told apart from a build made before it. */}
          {app.platform?.version && (
            <span className="text-xs text-zinc-400 dark:text-zinc-500">{formatVersion(app.platform.version)}</span>
          )}
          <span className="chip" title={t("summary.online", { on: connected, total })}>
            {t("summary.online", { on: connected, total })}
          </span>
          {wide && (
            <nav className="ml-auto flex gap-1" aria-label={t("tab.tunnels")}>
              {TABS.map(({ id, labelKey, icon: Icon }) => (
                <button
                  key={id}
                  type="button"
                  onClick={() => setTab(id)}
                  aria-current={tab === id ? "page" : undefined}
                  className={`flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-sm font-medium transition-colors focus-visible:ring-2 focus-visible:ring-sky-500 focus-visible:outline-none ${
                    tab === id
                      ? "bg-sky-100 text-sky-700 dark:bg-sky-950 dark:text-sky-300"
                      : "text-zinc-600 hover:bg-zinc-200 dark:text-zinc-300 dark:hover:bg-zinc-800"
                  }`}
                >
                  <Icon size={15} aria-hidden />
                  {t(labelKey)}
                </button>
              ))}
            </nav>
          )}
        </div>
        {!app.online && (
          <p className="bg-amber-100 px-4 py-1 text-center text-xs text-amber-800 dark:bg-amber-950/60 dark:text-amber-200">
            {t("boot.offline")}
          </p>
        )}
      </header>

      <main className="flex-1 px-4 py-4 pb-20 sm:pb-6">
        {tab === "tunnels" && (
          <TunnelsScreen
            onAddServer={() => setEditor({ server: null })}
            onEditServer={(server) => setEditor({ server })}
            onAddTunnel={(server) => setEditor({ server, addTunnelRow: true })}
            onDeleteServer={(server) => setToDelete(server)}
          />
        )}
        {tab === "logs" && <LogsScreen />}
        {tab === "settings" && <SettingsScreen />}
      </main>

      {!wide && (
        <nav className="fixed inset-x-0 bottom-0 z-40 border-t border-zinc-200 bg-white/95 pb-[env(safe-area-inset-bottom)] backdrop-blur dark:border-zinc-800 dark:bg-zinc-900/95">
          <div className="mx-auto flex max-w-[960px]">
            {TABS.map(({ id, labelKey, icon: Icon }) => (
              <button
                key={id}
                type="button"
                onClick={() => setTab(id)}
                aria-current={tab === id ? "page" : undefined}
                className={`flex flex-1 cursor-pointer flex-col items-center gap-0.5 py-2 text-[11px] font-medium focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-sky-500 focus-visible:outline-none ${
                  tab === id ? "text-sky-600 dark:text-sky-400" : "text-zinc-500 dark:text-zinc-400"
                }`}
              >
                <Icon size={18} aria-hidden />
                {t(labelKey)}
              </button>
            ))}
          </div>
        </nav>
      )}

      {editor && <ServerEditor request={editor} onClose={() => setEditor(null)} />}

      {toDelete && (
        <ConfirmDialog
          title={t("server.deleteTitle")}
          text={t("server.deleteText", { name: editingName })}
          confirmLabel={t("server.delete")}
          onCancel={() => setToDelete(null)}
          onConfirm={async () => {
            const ok = await runAction(() => client.serverDelete(toDelete.id));
            if (ok) setToDelete(null);
          }}
        />
      )}

      <Toasts />
    </div>
  );
}

/** Applies settings.theme as the .dark class on <html>. */
function useTheme(theme: Theme) {
  useEffect(() => {
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const apply = () => {
      const dark = theme === "dark" || (theme === "system" && mq.matches);
      document.documentElement.classList.toggle("dark", dark);
    };
    apply();
    mq.addEventListener("change", apply);
    return () => mq.removeEventListener("change", apply);
  }, [theme]);
}

function BootGate({ error, onRetry }: { error: string | null; onRetry: () => void }) {
  return (
    <div className="flex min-h-dvh flex-col items-center justify-center gap-3 px-6 text-center">
      {error === null ? (
        <>
          <Loader2 size={28} className="animate-spin text-sky-500" aria-hidden />
          <p className="text-sm text-zinc-500 dark:text-zinc-400">{t("boot.connecting")}</p>
        </>
      ) : (
        <>
          <Network size={28} className="text-red-500" aria-hidden />
          <p className="font-medium">{t("boot.failed")}</p>
          <p className="max-w-sm break-all text-xs text-zinc-500 dark:text-zinc-400">{error}</p>
          <button type="button" className="btn btn-primary mt-1" onClick={onRetry}>
            {t("boot.retry")}
          </button>
        </>
      )}
    </div>
  );
}
