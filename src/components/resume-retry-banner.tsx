"use client";

import { useRouter } from "next/navigation";
import { useRef, useState } from "react";
import { retryCaseResume } from "@/app/expediente-actions";

export function ResumeRetryBanner({
  caseId,
  initialNotice,
}: Readonly<{
  caseId: string;
  initialNotice?: string;
}>) {
  const router = useRouter();
  const inFlightRef = useRef(false);
  const [loading, setLoading] = useState(false);
  const [resumed, setResumed] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function handleRetry() {
    if (inFlightRef.current || resumed) return;
    inFlightRef.current = true;
    setLoading(true);
    setError(null);

    try {
      const result = await retryCaseResume(caseId);
      if (result.resumed) {
        setResumed(true);
        router.refresh();
      } else {
        setError(result.error);
      }
    } catch {
      setError("No pudimos conectar con el asistente. Tu respuesta sigue guardada; intenta nuevamente.");
    } finally {
      inFlightRef.current = false;
      setLoading(false);
    }
  }

  if (resumed) {
    return (
      <p role="status" className="text-sm text-success">
        El trámite se reanudó correctamente.
      </p>
    );
  }

  return (
    <div className="space-y-2.5 rounded-xl border border-divider bg-tint/60 p-4">
      <p role="status" className="text-sm text-ink">
        {initialNotice ?? "Tu respuesta quedó guardada, pero la reanudación automática está pendiente."}
      </p>
      {error && (
        <p role="alert" className="text-sm text-error">
          {error}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-3">
        <button
          type="button"
          className="button button-primary"
          disabled={loading}
          aria-busy={loading}
          onClick={handleRetry}
        >
          {loading ? "Reanudando…" : "Reintentar"}
        </button>
      </div>
    </div>
  );
}
