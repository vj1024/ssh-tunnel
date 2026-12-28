// 设置 screen: general preferences plus the options of the shell the UI runs
// in. Every change saves immediately with the merged settings.

import { BatteryCharging } from "lucide-react";
import type { ReactNode } from "react";
import { client } from "../api/client";
import { formatVersion } from "../format";
import { t } from "../i18n";
import { runAction, updateSettings, useApp } from "../store";
import { Switch } from "../components/ui";
import type { Lang, Theme } from "../api/types";

const has = (features: string[] | undefined, f: string) => features?.includes(f) ?? false;

export function SettingsScreen() {
  const { config, platform } = useApp();
  if (!config) return null;
  const settings = config.settings;
  const feat = (f: string) => has(platform?.features, f);
  const id = platform?.id ?? "";

  // Only the shell's own options are shown. The features cannot tell the two
  // sections apart ("autostart" exists on Windows and on Android), so the
  // sections follow the platform id and the features decide what is inside.
  const isWindows = id === "windows";
  const isAndroid = id === "android";

  // Shell-specific booleans live in settings.platform; fall back to the
  // defaults the shell reported in platform.get.
  const platformVal = (key: string): boolean => {
    const v = settings.platform[key];
    if (typeof v === "boolean") return v;
    return platform?.settings[key] === true;
  };
  const setPlatformVal = (key: string, v: boolean) => {
    void updateSettings((s) => ({ ...s, platform: { ...s.platform, [key]: v } }));
  };

  return (
    <div className="mx-auto flex max-w-xl flex-col gap-4">
      <Card title={t("settings.general")}>
        <SelectRow
          label={t("settings.language")}
          value={settings.lang}
          onChange={(v) => void updateSettings((s) => ({ ...s, lang: v as Lang }))}
          options={[
            { value: "zh", label: "中文" },
            { value: "en", label: "English" },
          ]}
        />
        <SelectRow
          label={t("settings.theme")}
          value={settings.theme}
          onChange={(v) => void updateSettings((s) => ({ ...s, theme: v as Theme }))}
          options={[
            { value: "system", label: t("settings.themeSystem") },
            { value: "light", label: t("settings.themeLight") },
            { value: "dark", label: t("settings.themeDark") },
          ]}
        />
        <SwitchRow
          label={t("settings.autoConnect")}
          checked={settings.autoConnect}
          onChange={(v) => void updateSettings((s) => ({ ...s, autoConnect: v }))}
        />
      </Card>

      {isWindows && (
        <Card title={t("settings.windows")}>
          {feat("autostart") && (
            <SwitchRow
              label={t("settings.autostart")}
              checked={platformVal("autostart")}
              onChange={(v) => setPlatformVal("autostart", v)}
            />
          )}
          {feat("tray") && (
            <SwitchRow
              label={t("settings.closeToTray")}
              checked={platformVal("closeToTray")}
              onChange={(v) => setPlatformVal("closeToTray", v)}
            />
          )}
          {feat("restart") && (
            // A second way out next to the tray menu: closing the window only
            // hides it, and the tray may be hard to reach.
            <div className="flex items-center justify-between gap-3 py-2.5">
              <span className="text-sm">{t("settings.app")}</span>
              <div className="flex gap-2">
                <button type="button" className="btn" onClick={() => void client.platformRestart().catch(() => {})}>
                  {t("settings.restart")}
                </button>
                <button type="button" className="btn" onClick={() => void client.platformQuit().catch(() => {})}>
                  {t("settings.quit")}
                </button>
              </div>
            </div>
          )}
        </Card>
      )}

      {isAndroid && (
        <Card title={t("settings.android")}>
          {feat("wakeLock") && (
            <SwitchRow
              label={t("settings.stableMode")}
              help={t("settings.stableModeHelp")}
              checked={platformVal("stableMode")}
              onChange={(v) => setPlatformVal("stableMode", v)}
            />
          )}
          {feat("autostart") && (
            <SwitchRow
              label={t("settings.autostart")}
              checked={platformVal("autostart")}
              onChange={(v) => setPlatformVal("autostart", v)}
            />
          )}
          {feat("battery") && (
            <div className="py-1.5">
              <div className="flex items-center justify-between gap-3">
                <span className="text-sm">{t("settings.batteryGuide")}</span>
                <button
                  type="button"
                  className="btn text-xs"
                  onClick={() => void runAction(() => client.platformBatteryGuide())}
                >
                  <BatteryCharging size={14} aria-hidden />
                  {t("settings.batteryOpen")}
                </button>
              </div>
              <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">{t("settings.batteryHelp")}</p>
            </div>
          )}
        </Card>
      )}

      <Card title={t("settings.about")}>
        <div className="flex items-center justify-between py-1.5">
          <span className="text-sm font-medium">SSH Tunnel</span>
          <span className="text-xs text-zinc-500 dark:text-zinc-400">
            {platform
              ? `${platform.name} · ${platform.version ? formatVersion(platform.version) : t("settings.versionUnknown")}`
              : t("settings.versionUnknown")}
          </span>
        </div>
      </Card>
    </div>
  );
}

function Card({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="card px-4 py-2">
      <h3 className="py-2 text-sm font-semibold">{title}</h3>
      <div className="divide-y divide-zinc-100 border-t border-zinc-100 dark:divide-zinc-800 dark:border-zinc-800">
        {children}
      </div>
    </section>
  );
}

function SwitchRow({
  label,
  help,
  checked,
  onChange,
}: {
  label: string;
  help?: string;
  checked: boolean;
  onChange: (v: boolean) => void;
}) {
  return (
    <div className="flex items-center justify-between gap-3 py-2.5">
      <div className="min-w-0">
        <p className="text-sm">{label}</p>
        {help && <p className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">{help}</p>}
      </div>
      <Switch checked={checked} onChange={onChange} label={label} />
    </div>
  );
}

function SelectRow({
  label,
  value,
  options,
  onChange,
}: {
  label: string;
  value: string;
  options: { value: string; label: string }[];
  onChange: (v: string) => void;
}) {
  return (
    <div className="flex items-center justify-between gap-3 py-2">
      <span className="text-sm">{label}</span>
      <select className="input w-auto text-sm" aria-label={label} value={value} onChange={(e) => onChange(e.target.value)}>
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </div>
  );
}
