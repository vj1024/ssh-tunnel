// Small shared UI primitives: state dots, switch, toasts, dropdown menu.

import { useId, useState } from "react";
import { MoreVertical } from "lucide-react";
import { useClickOutside } from "../hooks";
import { dismissToast, useApp } from "../store";
import { t } from "../i18n";

export type DotTone = "green" | "sky" | "amber" | "red" | "gray";

const dotColors: Record<DotTone, string> = {
  green: "bg-emerald-500",
  sky: "bg-sky-500",
  amber: "bg-amber-500",
  red: "bg-red-500",
  gray: "bg-zinc-400 dark:bg-zinc-600",
};

/** Status dot; `pulse` adds the breathing animation used while connecting. */
export function StatusDot({ tone, pulse, size = 2.5 }: { tone: DotTone; pulse?: boolean; size?: number }) {
  return (
    <span
      aria-hidden
      className={`inline-block shrink-0 rounded-full ${dotColors[tone]} ${pulse ? "animate-pulse" : ""}`}
      style={{ width: `${size * 4}px`, height: `${size * 4}px` }}
    />
  );
}

/** Accessible toggle switch. */
export function Switch({
  checked,
  onChange,
  label,
  disabled,
}: {
  checked: boolean;
  onChange: (v: boolean) => void;
  label?: string;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={`relative h-5.5 w-10 shrink-0 cursor-pointer rounded-full transition-colors focus-visible:ring-2 focus-visible:ring-sky-500 focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-50 ${
        checked ? "bg-sky-600" : "bg-zinc-300 dark:bg-zinc-700"
      }`}
    >
      <span
        className={`absolute top-0.5 left-0.5 h-4.5 w-4.5 rounded-full bg-white shadow transition-transform ${
          checked ? "translate-x-4.5" : ""
        }`}
      />
    </button>
  );
}

/** Error/info toasts pinned above the content. */
export function Toasts() {
  const { toasts } = useApp();
  if (toasts.length === 0) return null;
  return (
    <div className="pointer-events-none fixed inset-x-0 bottom-16 z-[60] flex flex-col items-center gap-2 px-4 sm:bottom-6">
      {toasts.map((toast) => (
        <button
          key={toast.id}
          type="button"
          onClick={() => dismissToast(toast.id)}
          className={`pointer-events-auto max-w-full cursor-pointer rounded-lg px-3.5 py-2 text-sm text-white shadow-lg focus-visible:ring-2 focus-visible:ring-white focus-visible:outline-none ${
            toast.kind === "error" ? "bg-red-600" : "bg-zinc-800 dark:bg-zinc-700"
          }`}
        >
          {toast.text}
        </button>
      ))}
    </div>
  );
}

export interface MenuItem {
  label: string;
  danger?: boolean;
  onSelect: () => void;
}

/** "⋮" dropdown used in card headers. */
export function DropdownMenu({ items, ariaLabel }: { items: MenuItem[]; ariaLabel: string }) {
  const [open, setOpen] = useState(false);
  const ref = useClickOutside<HTMLDivElement>(() => setOpen(false));
  const id = useId();
  return (
    <div className="relative" ref={ref}>
      <button
        type="button"
        aria-label={ariaLabel}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => setOpen((v) => !v)}
        className="btn btn-ghost h-8 w-8 p-0"
      >
        <MoreVertical size={16} />
      </button>
      {open && (
        <div
          id={id}
          role="menu"
          className="absolute right-0 z-30 mt-1 w-40 overflow-hidden rounded-lg border border-zinc-200 bg-white py-1 shadow-lg dark:border-zinc-700 dark:bg-zinc-800"
        >
          {items.map((item) => (
            <button
              key={item.label}
              type="button"
              role="menuitem"
              className={`menu-item ${item.danger ? "text-red-600 dark:text-red-400" : ""}`}
              onClick={() => {
                setOpen(false);
                item.onSelect();
              }}
            >
              {item.label}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

/** Consistent labelled state text next to dots. */
export function stateTone(state: string): { tone: DotTone; pulse: boolean } {
  switch (state) {
    case "connected":
    case "listening":
      return { tone: "green", pulse: false };
    case "connecting":
      return { tone: "sky", pulse: true };
    case "reconnecting":
      // A connection that was up and is gone is a warning, not a neutral blue.
      return { tone: "amber", pulse: true };
    case "error":
    case "failed":
      return { tone: "red", pulse: false };
    default:
      return { tone: "gray", pulse: false };
  }
}

// A tunnel keeps its local port while its server reconnects, so "listening"
// on its own does not mean that anything can go through: while the session
// is down, the tunnel shows the session's state.
export function tunnelTone(
  tunnelState: string,
  serverState: string | undefined,
): { tone: DotTone; pulse: boolean } {
  if (
    tunnelState === "listening" &&
    (serverState === "connecting" || serverState === "reconnecting" || serverState === "error")
  ) {
    return stateTone(serverState);
  }
  return stateTone(tunnelState);
}

export function stateLabel(state: string): string {
  switch (state) {
    case "idle":
      return t("state.idle");
    case "connecting":
      return t("state.connecting");
    case "connected":
      return t("state.connected");
    case "reconnecting":
      return t("state.reconnecting");
    case "error":
      return t("state.error");
    default:
      return state;
  }
}
