import type { ReactNode } from "react";
import { Check, Circle, Clock3, Info } from "lucide-react";
import { StatusBadge, type StatusTone } from "@/components/procedure-ui";

interface TimelineEntry {
  readonly id: string;
  readonly title: string;
  readonly status?: { label: string; tone: StatusTone };
  readonly date?: { iso: string; label: string };
  readonly children?: ReactNode;
}

const nodes = {
  green: { Icon: Check, color: "bg-success-soft text-success" },
  blue: { Icon: Clock3, color: "bg-primary-soft text-primary" },
  amber: { Icon: Info, color: "bg-warning-soft text-warning" },
  neutral: { Icon: Circle, color: "bg-inset text-muted" },
};

export function ProcedureTimeline({ entries }: Readonly<{ entries: readonly TimelineEntry[] }>) {
  return (
    <ol role="list">
      {entries.map(({ id, title, status, date, children }) => {
        const { Icon, color } = nodes[status?.tone ?? "neutral"];
        return (
          <li key={id} className="relative grid grid-cols-[2rem_minmax(0,1fr)] gap-3 pb-6 last:pb-0 before:absolute before:top-8 before:bottom-0 before:left-4 before:-translate-x-1/2 before:border-l before:border-divider last:before:hidden">
            <span aria-hidden="true" className={`grid size-8 place-items-center rounded-full ${color}`}>
              <Icon size={15} />
            </span>
            <div className="min-w-0 space-y-2 py-1">
              {date && <time dateTime={date.iso} className="block text-xs tabular-nums text-muted">{date.label}</time>}
              <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                <h3 className="min-w-0 wrap-anywhere font-semibold">{title}</h3>
                {status && <StatusBadge tone={status.tone}>{status.label}</StatusBadge>}
              </div>
              {children}
            </div>
          </li>
        );
      })}
    </ol>
  );
}
