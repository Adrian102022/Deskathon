import type { ReactNode } from "react";
import { Check, Circle, Clock3, AlertCircle } from "lucide-react";
import { StatusBadge, type StatusTone } from "@/components/procedure-ui";

interface TimelineEntry {
  readonly id: string;
  readonly title: string;
  readonly status?: { label: string; tone: StatusTone };
  readonly date?: { iso: string; label: string };
  readonly children?: ReactNode;
}

const nodes: Record<StatusTone, { Icon: typeof Check; color: string }> = {
  green: { Icon: Check, color: "border border-success/35 bg-success-soft text-success" },
  blue: { Icon: Clock3, color: "border border-primary/35 bg-primary-soft text-primary" },
  cyan: { Icon: Clock3, color: "border border-cyan/35 bg-cyan-soft text-cyan" },
  amber: { Icon: AlertCircle, color: "border border-warning/35 bg-warning-soft text-warning" },
  neutral: { Icon: Circle, color: "border border-divider bg-inset text-muted" },
};

export function ProcedureTimeline({ entries }: Readonly<{ entries: readonly TimelineEntry[] }>) {
  return (
    <ol role="list" className="space-y-0">
      {entries.map(({ id, title, status, date, children }, index) => {
        const tone = status?.tone ?? "neutral";
        const { Icon, color } = nodes[tone];
        const isActive = tone === "blue" || tone === "cyan";

        return (
          <li
            key={id}
            className="relative grid grid-cols-[2rem_minmax(0,1fr)] gap-3 pb-5 last:pb-0 before:absolute before:top-8 before:bottom-0 before:left-4 before:-translate-x-1/2 before:border-l before:border-divider last:before:hidden"
          >
            <span aria-hidden="true" className={`relative z-10 grid size-8 place-items-center rounded-full ${color}`}>
              {tone === "neutral" ? (
                <span className="font-mono text-xs font-semibold tabular-nums">{index + 1}</span>
              ) : (
                <Icon size={15} className={isActive ? "agent-pulse" : undefined} />
              )}
            </span>
            <div className="min-w-0 space-y-1.5 pt-1">
              {date && (
                <time dateTime={date.iso} className="block font-mono text-xs tabular-nums text-muted">
                  {date.label}
                </time>
              )}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="min-w-0 wrap-anywhere text-sm font-semibold text-ink">{title}</h3>
                {status && (
                  <StatusBadge tone={status.tone} pulse={isActive}>
                    {status.label}
                  </StatusBadge>
                )}
              </div>
              {children}
            </div>
          </li>
        );
      })}
    </ol>
  );
}
