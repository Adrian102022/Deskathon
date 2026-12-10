"use client";

import { ArrowRight, Pause, Play } from "lucide-react";
import Link from "next/link";
import { useState } from "react";
import { AssistantMark } from "@/components/assistant-mark";
import { ProgressBar, StatusBadge, type StatusTone } from "@/components/procedure-ui";

export function ExecutionMonitor({
  title,
  objective,
  statusLabel,
  statusTone,
  percent,
  stepLabel,
  active,
  canPause = true,
  nextAction,
  warningMessage,
}: Readonly<{
  title: string;
  objective: string;
  statusLabel: string;
  statusTone: StatusTone;
  percent: number;
  stepLabel: string;
  active: boolean;
  canPause?: boolean;
  nextAction?: { href: string; label: string };
  warningMessage?: string;
}>) {
  const [paused, setPaused] = useState(false);

  const effectiveTone: StatusTone = paused ? "amber" : statusTone;
  const effectiveLabel = paused ? "En pausa" : statusLabel;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-divider bg-panel px-4 py-3.5 sm:px-5">
        <div className="flex min-w-0 items-center gap-3">
          <AssistantMark size={38} active={active && !paused} paused={paused} />
          <div className="min-w-0">
            <h1 className="wrap-anywhere text-lg font-semibold leading-snug sm:text-2xl">
              {title}
            </h1>
            <div className="mt-1 flex flex-wrap items-center gap-2">
              <StatusBadge tone={effectiveTone} pulse={active && !paused} paused={paused}>
                {effectiveLabel}
              </StatusBadge>
            </div>
          </div>
        </div>

        {canPause && (
          <button
            type="button"
            aria-pressed={paused}
            onClick={() => setPaused((prev) => !prev)}
            className="button button-secondary min-h-10 shrink-0 px-3.5 text-xs sm:text-sm"
          >
            {paused ? (
              <>
                <Play size={15} aria-hidden="true" />
                <span>Reanudar</span>
              </>
            ) : (
              <>
                <Pause size={15} aria-hidden="true" />
                <span>Pausar ejecución</span>
              </>
            )}
          </button>
        )}
      </div>

      <section
        aria-labelledby="estado-autorizacion"
        className="result-reveal space-y-5 rounded-2xl border border-divider bg-panel p-5 sm:p-6"
      >
        <div className="space-y-2">
          <h2 id="estado-autorizacion" tabIndex={-1} className="text-sm font-semibold text-cyan">
            {nextAction ? "Objetivo actual y siguiente paso" : "Objetivo actual"}
          </h2>
          <p className="max-w-prose text-sm leading-relaxed text-ink/90 sm:text-base">{objective}</p>
        </div>

        <ProgressBar
          percent={percent}
          label={paused ? `${stepLabel} · Seguimiento en pausa` : stepLabel}
          paused={paused}
        />

        {warningMessage && (
          <p role="status" className="rounded-xl border border-warning/25 bg-warning-soft p-3 text-sm text-warning">
            {warningMessage}
          </p>
        )}

        {paused && (
          <p role="status" className="rounded-xl border border-divider bg-tint p-3 text-sm text-muted">
            Pausaste la actualización visual en esta pantalla. Puedes reanudarla cuando quieras o continuar con tu siguiente paso.
          </p>
        )}

        {nextAction && (
          <div className="pt-1">
            <Link href={nextAction.href} className="button button-primary w-full sm:w-auto">
              <span>{nextAction.label}</span>
              <ArrowRight size={16} aria-hidden="true" />
            </Link>
          </div>
        )}
      </section>
    </div>
  );
}
