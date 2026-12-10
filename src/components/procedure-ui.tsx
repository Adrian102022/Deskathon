import type { ReactNode } from "react";
import { ChevronDown } from "lucide-react";

const badgeTone = {
  blue: "border border-primary/25 bg-primary-soft text-primary",
  cyan: "border border-cyan/25 bg-cyan-soft text-cyan",
  green: "border border-success/25 bg-success-soft text-success",
  amber: "border border-warning/25 bg-warning-soft text-warning",
  neutral: "border border-divider bg-inset text-muted",
};

export type StatusTone = keyof typeof badgeTone;

export function StatusBadge({
  tone,
  pulse = false,
  paused = false,
  children,
}: Readonly<{
  tone: StatusTone;
  pulse?: boolean;
  paused?: boolean;
  children: ReactNode;
}>) {
  return (
    <span className={`inline-flex w-fit max-w-full items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-semibold ${badgeTone[tone]}`}>
      <span
        aria-hidden="true"
        data-paused={paused ? "true" : undefined}
        className={`size-1.5 shrink-0 rounded-full bg-current ${pulse ? "agent-pulse" : ""}`}
      />
      <span className="truncate">{children}</span>
    </span>
  );
}

export function Disclosure({
  title,
  defaultOpen = false,
  children,
}: Readonly<{
  title: string;
  defaultOpen?: boolean;
  children: ReactNode;
}>) {
  return (
    <details open={defaultOpen} className="disclosure border-t border-divider py-1">
      <summary>
        <span>{title}</span>
        <ChevronDown size={18} className="disclosure-icon shrink-0 text-muted transition-transform duration-150" aria-hidden="true" />
      </summary>
      <div className="pb-4 pt-1">{children}</div>
    </details>
  );
}

export function Panel({
  as: Element = "section",
  className = "",
  children,
}: Readonly<{
  as?: "section" | "article";
  className?: string;
  children: ReactNode;
}>) {
  return <Element className={`panel ${className}`}>{children}</Element>;
}

export function DetailList({
  items,
  columns = 1,
}: Readonly<{
  items: readonly { label: string; value: ReactNode }[];
  columns?: 1 | 2;
}>) {
  return (
    <dl className={`grid gap-x-6 gap-y-4 text-sm ${columns === 2 ? "sm:grid-cols-2" : ""}`}>
      {items.map(({ label, value }) => (
        <div key={label} className="min-w-0">
          <dt className="mb-1 text-xs font-medium text-muted">{label}</dt>
          <dd className="font-medium wrap-anywhere whitespace-pre-wrap text-ink">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function ProgressBar({
  percent,
  label,
  paused = false,
}: Readonly<{
  percent: number;
  label: string;
  paused?: boolean;
}>) {
  const safePercent = Math.max(0, Math.min(100, percent));
  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between gap-2 text-xs">
        <span className="text-muted">{label}</span>
        <span className="font-mono font-semibold tabular-nums text-ink">{safePercent}%</span>
      </div>
      <div
        role="progressbar"
        aria-valuenow={safePercent}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-label={label}
        className="progress-track"
      >
        <div
          className={`progress-fill ${paused ? "opacity-60" : ""}`}
          style={{ width: `${safePercent}%` }}
        />
      </div>
    </div>
  );
}
