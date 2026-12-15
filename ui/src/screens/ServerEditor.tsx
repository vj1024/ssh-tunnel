// Server editor modal: basics, auth, advanced keepalive options and an
// inline tunnel table. Saving sends the full server object back to the
// engine, which assigns IDs and clears stale host keys.

import { useEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { ChevronDown, Eye, EyeOff, Plus, X } from "lucide-react";
import { client } from "../api/client";
import { t } from "../i18n";
import { runAction } from "../store";
import { Modal } from "../components/Modal";
import { Switch } from "../components/ui";
import type { AuthType, Server, Tunnel, TunnelType } from "../api/types";

export interface EditorRequest {
  server: Server | null;
  /** Open with an extra blank tunnel row (the card's 添加隧道 action). */
  addTunnelRow?: boolean;
}

interface TunnelDraft {
  id: string;
  name: string;
  type: TunnelType;
  listenAddr: string;
  listenPort: string;
  destHost: string;
  destPort: string;
  enabled: boolean;
}

interface Draft {
  name: string;
  host: string;
  port: string;
  user: string;
  authType: AuthType;
  password: string;
  privateKey: string;
  keyPassphrase: string;
  intervalSec: string;
  timeoutSec: string;
  maxMissed: string;
  tunnels: TunnelDraft[];
}

function blankTunnel(): TunnelDraft {
  return {
    id: "",
    name: "",
    type: "local",
    listenAddr: "127.0.0.1",
    listenPort: "",
    destHost: "127.0.0.1",
    destPort: "",
    enabled: true,
  };
}

function tunnelToDraft(t: Tunnel): TunnelDraft {
  return {
    id: t.id,
    name: t.name,
    type: t.type,
    listenAddr: t.listenAddr,
    listenPort: String(t.listenPort || ""),
    destHost: t.destHost ?? "127.0.0.1",
    destPort: t.destPort ? String(t.destPort) : "",
    enabled: t.enabled,
  };
}

function serverToDraft(s: Server, addTunnelRow: boolean): Draft {
  const tunnels = s.tunnels.map(tunnelToDraft);
  if (addTunnelRow) tunnels.push(blankTunnel());
  return {
    name: s.name,
    host: s.host,
    port: String(s.port || 22),
    user: s.user,
    authType: s.authType,
    password: s.password ?? "",
    privateKey: s.privateKey ?? "",
    keyPassphrase: s.keyPassphrase ?? "",
    intervalSec: String(s.keepAlive.intervalSec || 20),
    timeoutSec: String(s.keepAlive.timeoutSec || 5),
    maxMissed: String(s.keepAlive.maxMissed || 3),
    tunnels,
  };
}

function newDraft(): Draft {
  return {
    name: "",
    host: "",
    port: "22",
    user: "",
    authType: "password",
    password: "",
    privateKey: "",
    keyPassphrase: "",
    intervalSec: "20",
    timeoutSec: "5",
    maxMissed: "3",
    tunnels: [blankTunnel()],
  };
}

// Intended for the engine: empty numeric fields become 0 (the engine then
// applies its defaults or reports a proper validation error).
function numOf(s: string): number {
  const v = s.trim();
  return v === "" ? 0 : Number(v);
}

export function ServerEditor({ request, onClose }: { request: EditorRequest; onClose: () => void }) {
  const existing = request.server;
  const [draft, setDraft] = useState<Draft>(() =>
    existing ? serverToDraft(existing, request.addTunnelRow ?? false) : newDraft(),
  );
  const [showPassword, setShowPassword] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const tunnelsRef = useRef<HTMLDivElement>(null);
  const newPortRef = useRef<HTMLInputElement>(null);

  const isNew = !existing;

  // 添加隧道 jumps to the tunnel table and focuses the new row's port.
  useEffect(() => {
    if (request.addTunnelRow) {
      tunnelsRef.current?.scrollIntoView({ block: "start" });
      newPortRef.current?.focus();
    }
  }, [request.addTunnelRow]);

  const patch = (p: Partial<Draft>) => setDraft((d) => ({ ...d, ...p }));
  const patchTunnel = (i: number, p: Partial<TunnelDraft>) =>
    setDraft((d) => ({ ...d, tunnels: d.tunnels.map((tn, j) => (j === i ? { ...tn, ...p } : tn)) }));

  const setAuthType = (authType: AuthType) => patch({ authType });

  const save = async () => {
    setError(null);
    for (const [i, tn] of draft.tunnels.entries()) {
      for (const field of [tn.listenPort, tn.destPort]) {
        const v = field.trim();
        if (v !== "" && (!/^\d+$/.test(v) || Number(v) > 65535)) {
          setError(t("editor.portInvalid", { n: i + 1 }));
          return;
        }
      }
    }
    const server: Server = {
      id: existing?.id ?? "",
      name: draft.name.trim(),
      host: draft.host.trim(),
      port: numOf(draft.port),
      user: draft.user.trim(),
      authType: draft.authType,
      // Secrets and the pinned host key are passed through unchanged; the
      // engine clears the pinned key itself when host or port change.
      password: draft.password,
      privateKey: draft.privateKey,
      keyPassphrase: draft.keyPassphrase,
      hostKey: existing?.hostKey,
      keyType: existing?.keyType,
      keepAlive: {
        intervalSec: numOf(draft.intervalSec),
        timeoutSec: numOf(draft.timeoutSec),
        maxMissed: numOf(draft.maxMissed),
      },
      tunnels: draft.tunnels.map((tn) => ({
        id: tn.id,
        name: tn.name.trim(),
        type: tn.type,
        listenAddr: tn.listenAddr.trim() || "127.0.0.1",
        listenPort: numOf(tn.listenPort),
        destHost: tn.type === "local" ? tn.destHost.trim() || "127.0.0.1" : "",
        destPort: tn.type === "local" ? numOf(tn.destPort) : 0,
        enabled: tn.enabled,
      })),
    };
    setSaving(true);
    const ok = await runAction(() => client.serverSave(server));
    setSaving(false);
    if (ok) onClose();
  };

  return (
    <Modal
      title={isNew ? t("editor.new") : t("editor.edit")}
      onClose={onClose}
      footer={
        <>
          {error && <p className="mr-auto text-sm text-red-600 dark:text-red-400">{error}</p>}
          <button type="button" className="btn" onClick={onClose}>
            {t("common.cancel")}
          </button>
          <button type="button" className="btn btn-primary" onClick={() => void save()} disabled={saving}>
            {saving ? t("common.saving") : t("common.save")}
          </button>
        </>
      }
    >
      <form className="flex flex-col gap-6" onSubmit={(e) => e.preventDefault()}>
        <Section title={t("editor.basic")}>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-4">
            <Field label={t("editor.name")} className="sm:col-span-4">
              <input
                className="input"
                value={draft.name}
                placeholder={t("editor.namePh")}
                onChange={(e) => patch({ name: e.target.value })}
              />
            </Field>
            <Field label={t("editor.host")} className="sm:col-span-2">
              <input
                className="input font-mono"
                value={draft.host}
                required
                placeholder="example.com"
                onChange={(e) => patch({ host: e.target.value })}
              />
            </Field>
            <Field label={t("editor.port")}>
              <input
                className="input font-mono"
                type="number" min={1} max={65535}
                value={draft.port}
                onChange={(e) => patch({ port: e.target.value })}
              />
            </Field>
            <Field label={t("editor.user")}>
              <input
                className="input"
                value={draft.user}
                required
                autoComplete="off"
                onChange={(e) => patch({ user: e.target.value })}
              />
            </Field>
          </div>
        </Section>

        <Section title={t("editor.auth")}>
          <div className="mb-3 flex gap-2" role="radiogroup" aria-label={t("editor.auth")}>
            <RadioCard label={t("editor.authPassword")} checked={draft.authType === "password"} onChange={() => setAuthType("password")} />
            <RadioCard label={t("editor.authKey")} checked={draft.authType === "key"} onChange={() => setAuthType("key")} />
          </div>
          {draft.authType === "password" ? (
            <Field label={t("editor.password")}>
              <div className="relative">
                <input
                  className="input pr-10"
                  type={showPassword ? "text" : "password"}
                  value={draft.password}
                  autoComplete="new-password"
                  onChange={(e) => patch({ password: e.target.value })}
                />
                <button
                  type="button"
                  className="absolute inset-y-0 right-1.5 my-auto flex h-7 w-7 cursor-pointer items-center justify-center rounded text-zinc-500 hover:bg-zinc-100 dark:hover:bg-zinc-800"
                  aria-label={showPassword ? t("editor.hidePassword") : t("editor.showPassword")}
                  onClick={() => setShowPassword((v) => !v)}
                >
                  {showPassword ? <EyeOff size={15} /> : <Eye size={15} />}
                </button>
              </div>
            </Field>
          ) : (
            <>
              <Field label={t("editor.privateKey")}>
                <textarea
                  className="input min-h-32 font-mono text-xs"
                  value={draft.privateKey}
                  placeholder={t("editor.privateKeyPh")}
                  spellCheck={false}
                  onChange={(e) => patch({ privateKey: e.target.value })}
                />
              </Field>
              <Field label={`${t("editor.keyPassphrase")} (${t("editor.optionalPh")})`}>
                <input
                  className="input"
                  type="password"
                  value={draft.keyPassphrase}
                  autoComplete="new-password"
                  onChange={(e) => patch({ keyPassphrase: e.target.value })}
                />
              </Field>
            </>
          )}
        </Section>

        <Section
          title={
            <button
              type="button"
              className="flex cursor-pointer items-center gap-1 text-sm font-semibold"
              aria-expanded={showAdvanced}
              onClick={() => setShowAdvanced((v) => !v)}
            >
              {t("editor.advanced")}
              <ChevronDown size={15} className={showAdvanced ? "rotate-180 transition-transform" : "transition-transform"} />
            </button>
          }
        >
          {showAdvanced && (
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <Field label={t("editor.keepalive")}>
                <input className="input" type="number" min={1} max={3600} value={draft.intervalSec} onChange={(e) => patch({ intervalSec: e.target.value })} />
              </Field>
              <Field label={t("editor.timeout")}>
                <input className="input" type="number" min={1} max={60} value={draft.timeoutSec} onChange={(e) => patch({ timeoutSec: e.target.value })} />
              </Field>
              <Field label={t("editor.maxMissed")}>
                <input className="input" type="number" min={1} max={10} value={draft.maxMissed} onChange={(e) => patch({ maxMissed: e.target.value })} />
              </Field>
            </div>
          )}
        </Section>

        <div ref={tunnelsRef}>
          <Section
            title={t("editor.tunnels")}
            action={
              <button
                type="button"
                className="btn btn-ghost text-sky-600 dark:text-sky-400"
                onClick={() => setDraft((d) => ({ ...d, tunnels: [...d.tunnels, blankTunnel()] }))}
              >
                <Plus size={15} aria-hidden />
                {t("tunnel.add")}
              </button>
            }
          >
            <div className="flex flex-col gap-3">
              {draft.tunnels.map((tn, i) => (
                <TunnelDraftRow
                  key={tn.id || `new-${i}`}
                  draft={tn}
                  index={i}
                  removable={draft.tunnels.length > 1}
                  listenPortRef={i === draft.tunnels.length - 1 && request.addTunnelRow ? newPortRef : undefined}
                  onChange={(p) => patchTunnel(i, p)}
                  onRemove={() => setDraft((d) => ({ ...d, tunnels: d.tunnels.filter((_, j) => j !== i) }))}
                />
              ))}
            </div>
          </Section>
        </div>
      </form>
    </Modal>
  );
}

function Section({ title, action, children }: { title: ReactNode; action?: ReactNode; children: ReactNode }) {
  return (
    <section>
      <div className="mb-2 flex items-center justify-between">
        {typeof title === "string" ? <h3 className="text-sm font-semibold">{title}</h3> : title}
        {action}
      </div>
      {children}
    </section>
  );
}

function Field({ label, className, children }: { label: string; className?: string; children: ReactNode }) {
  // A wrapping <label> gives the enclosed control an accessible name.
  return (
    <label className={`block ${className ?? ""}`}>
      <span className="label">{label}</span>
      {children}
    </label>
  );
}

function RadioCard({ label, checked, onChange }: { label: string; checked: boolean; onChange: () => void }) {
  return (
    <label
      className={`flex flex-1 cursor-pointer items-center justify-center gap-2 rounded-lg border px-3 py-2 text-sm font-medium transition-colors focus-within:ring-2 focus-within:ring-sky-500 ${
        checked
          ? "border-sky-500 bg-sky-50 text-sky-700 dark:bg-sky-950/60 dark:text-sky-300"
          : "border-zinc-300 text-zinc-600 dark:border-zinc-700 dark:text-zinc-300"
      }`}
    >
      <input type="radio" name="authType" checked={checked} onChange={onChange} className="sr-only" />
      {label}
    </label>
  );
}

function TunnelDraftRow({
  draft,
  index,
  removable,
  listenPortRef,
  onChange,
  onRemove,
}: {
  draft: TunnelDraft;
  index: number;
  removable: boolean;
  listenPortRef?: RefObject<HTMLInputElement | null>;
  onChange: (p: Partial<TunnelDraft>) => void;
  onRemove: () => void;
}) {
  const local = draft.type === "local";
  // When the destination port is filled and the listen port is still empty,
  // the listen port follows the destination port.
  const onDestPort = (v: string) => {
    if (draft.listenPort.trim() === "" && v.trim() !== "") onChange({ destPort: v, listenPort: v });
    else onChange({ destPort: v });
  };
  const ph = useMemo(() => `#${index + 1}`, [index]);
  return (
    <div className="rounded-lg border border-zinc-200 p-3 dark:border-zinc-700">
      <div className="mb-2 flex items-center gap-2">
        <select
          className="input w-auto"
          aria-label={t("editor.type")}
          value={draft.type}
          onChange={(e) => onChange({ type: e.target.value as TunnelType })}
        >
          <option value="local">{t("tunnel.local")}</option>
          <option value="socks5">{t("tunnel.socks5")}</option>
        </select>
        <input
          className="input flex-1"
          aria-label={t("editor.name")}
          placeholder={t("editor.namePh")}
          value={draft.name}
          onChange={(e) => onChange({ name: e.target.value })}
        />
        <label className="flex cursor-pointer items-center gap-1.5 text-xs text-zinc-600 dark:text-zinc-300">
          <Switch checked={draft.enabled} onChange={(v) => onChange({ enabled: v })} label={t("editor.enabled")} />
          {t("editor.enabled")}
        </label>
        {removable && (
          <button type="button" className="btn btn-ghost h-8 w-8 p-0 text-red-500" aria-label={t("editor.removeTunnel")} onClick={onRemove}>
            <X size={15} />
          </button>
        )}
      </div>
      <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
        <input
          className="input font-mono text-xs"
          aria-label={t("editor.listenAddr")}
          placeholder={t("editor.listenAddr")}
          value={draft.listenAddr}
          onChange={(e) => onChange({ listenAddr: e.target.value })}
        />
        <input
          ref={listenPortRef}
          className="input font-mono text-xs"
          type="number" min={1} max={65535}
          aria-label={t("editor.listenPort")}
          placeholder={`${t("editor.listenPort")} ${ph}`}
          value={draft.listenPort}
          onChange={(e) => onChange({ listenPort: e.target.value })}
        />
        {local && (
          <>
            <input
              className="input font-mono text-xs"
              aria-label={t("editor.destHost")}
              placeholder={t("editor.destHost")}
              value={draft.destHost}
              onChange={(e) => onChange({ destHost: e.target.value })}
            />
            <input
              className="input font-mono text-xs"
              type="number" min={1} max={65535}
              aria-label={t("editor.destPort")}
              placeholder={`${t("editor.destPort")} ${ph}`}
              value={draft.destPort}
              onChange={(e) => onDestPort(e.target.value)}
            />
          </>
        )}
      </div>
    </div>
  );
}
