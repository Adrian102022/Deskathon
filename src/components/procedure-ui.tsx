import type { ReactNode } from "react";
import { ChevronDown } from "lucide-react";

const badgeTone = {
  blue: "bg-primary-soft text-primary",
  green: "bg-success-soft text-success",
  amber: "bg-warning-soft text-warning",
  neutral: "bg-inset text-muted",
};

export type StatusTone = keyof typeof badgeTone;

export function StatusBadge({ tone, children }: Readonly<{ tone: StatusTone; children: ReactNode }>) {
  return (
    <span className={`inline-flex w-fit max-w-full items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-semibold ${badgeTone[tone]}`}>
      <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full bg-current" />
      {children}
    </span>
  );
}

export function Disclosure({ title, children }: Readonly<{ title: string; children: ReactNode }>) {
  return (
    <details className="disclosure border-t border-divider py-1">
      <summary>
        {title}
        <ChevronDown size={18} className="disclosure-icon shrink-0 text-muted" aria-hidden="true" />
      </summary>
      <div className="pb-4 pt-1">{children}</div>
    </details>
  );
}

export function Panel({ as: Element = "section", className = "", children }: Readonly<{
  as?: "section" | "article";
  className?: string;
  children: ReactNode;
}>) {
  return <Element className={`panel ${className}`}>{children}</Element>;
}

export function DetailList({ items, columns = 1 }: Readonly<{
  items: readonly { label: string; value: ReactNode }[];
  columns?: 1 | 2;
}>) {
  return (
    <dl className={`grid gap-x-6 gap-y-4 text-sm ${columns === 2 ? "sm:grid-cols-2" : ""}`}>
      {items.map(({ label, value }) => (
        <div key={label} className="min-w-0">
          <dt className="mb-1 text-muted">{label}</dt>
          <dd className="font-medium wrap-anywhere whitespace-pre-wrap">{value}</dd>
        </div>
      ))}
    </dl>
  );
}
