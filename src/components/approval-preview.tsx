"use client";

import { ArrowRight } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState, useTransition } from "react";
import { decideApproval } from "@/app/expediente-actions";

export function ApprovalPreview({
  binding,
  reviewAvailable = true,
}: Readonly<{
  binding?: { caseId: string; actionId: string; revision: number; approvalId: string };
  reviewAvailable?: boolean;
}>) {
  const router = useRouter();
  const [reviewed, setReviewed] = useState(false);
  const [message, setMessage] = useState("");
  const [pending, startTransition] = useTransition();

  function record(decision: "approved" | "rejected") {
    if (pending || !binding || (decision === "approved" && (!reviewed || !reviewAvailable))) return;
    setMessage("");
    startTransition(async () => {
      try {
        const result = await decideApproval({ ...binding, decision });
        if (result.saved) {
          document.getElementById("estado-autorizacion")?.focus();
          router.refresh();
        } else {
          setMessage(result.error ?? "No se pudo registrar la decisión.");
        }
      } catch {
        setMessage("No se pudo confirmar la decisión. Recarga el expediente antes de volver a intentarlo.");
      }
    });
  }

  return (
    <form
      className="space-y-4 border-t border-divider pt-5"
      aria-busy={pending}
      onSubmit={(event) => {
        event.preventDefault();
        if (!reviewed) return;
        if (binding) record("approved");
        else router.push("/completado");
      }}
    >
      <h3 className="text-base font-semibold text-ink">{binding ? "Tu decisión" : "Antes de continuar"}</h3>
      {binding && <p className="text-sm text-muted">Guardar tu autorización todavía no ejecuta la acción.</p>}
      {reviewAvailable && (
        <label className="flex min-h-11 cursor-pointer items-start gap-3 rounded-xl border border-outline bg-tint p-4 text-sm font-medium text-ink hover:border-primary/60 sm:text-base">
          <input
            type="checkbox"
            className="mt-0.5 size-5 shrink-0 accent-primary-fill"
            checked={reviewed}
            disabled={pending}
            onChange={(event) => setReviewed(event.currentTarget.checked)}
          />
          <span>
            {binding
              ? "Revisé a quién va dirigida la acción, los datos y los archivos incluidos."
              : "Ya revisé el expediente de ejemplo."}
          </span>
        </label>
      )}
      <div className="flex flex-col gap-3 sm:flex-row sm:justify-between">
        {binding ? (
          <button
            type="button"
            disabled={pending}
            className="button button-secondary"
            onClick={() => record("rejected")}
          >
            Rechazar esta acción
          </button>
        ) : (
          <Link href="/datos-faltantes" className="button button-quiet">
            Volver a revisar los datos
          </Link>
        )}
        {reviewAvailable && (
          <button type="submit" disabled={!reviewed || pending} className="button button-primary">
            <span>
              {binding ? (pending ? "Guardando…" : "Autorizar esta acción") : "Ver resultado de ejemplo"}
            </span>
            <ArrowRight size={16} aria-hidden="true" />
          </button>
        )}
      </div>
      {message && (
        <p role="alert" className="save-feedback rounded-xl border border-error/25 bg-error-soft p-3 text-sm text-error">
          {message}
        </p>
      )}
    </form>
  );
}
