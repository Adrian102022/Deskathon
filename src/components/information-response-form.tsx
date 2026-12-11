"use client";

import { useRouter } from "next/navigation";
import { useRef, useState, useTransition } from "react";
import { saveInformation } from "@/app/expediente-actions";
import { ResumeRetryBanner } from "@/components/resume-retry-banner";
import type { InformationRequest } from "@/features/cases/information";
import type { StoredCaseFile } from "@/features/cases/overview";

export function InformationResponseForm({ caseId, request, files }: Readonly<{
  caseId: string; request: InformationRequest; files: readonly StoredCaseFile[];
}>) {
  const router = useRouter();
  const [text, setText] = useState(request.response_text ?? "");
  const [documentId, setDocumentId] = useState(request.document_id ?? "");
  const [revision, setRevision] = useState(request.revision);
  const [message, setMessage] = useState(request.revision > 0 ? "Recuperamos tu borrador guardado." : "");
  const [error, setError] = useState<{ text: string; field?: boolean }>();
  const [submitted, setSubmitted] = useState(false);
  const [resumeNotice, setResumeNotice] = useState<string | null>(null);
  const [pending, startTransition] = useTransition();
  const textControl = useRef<HTMLTextAreaElement>(null);
  const documentControl = useRef<HTMLSelectElement>(null);
  const isDocument = request.response_kind === "document";
  const inputId = `respuesta-${request.id}`;

  function showError(text: string, field?: boolean) {
    setError({ text, field });
    if (field) (isDocument ? documentControl.current : textControl.current)?.focus();
  }

  if (submitted) {
    if (resumeNotice) {
      return <ResumeRetryBanner caseId={caseId} initialNotice={resumeNotice} />;
    }
    return <p role="status" className="text-sm">Tu respuesta quedó registrada en el expediente.</p>;
  }

  return (
    <form className="space-y-3" onSubmit={(event) => {
      event.preventDefault();
      if (pending) return;
      const submit = (event.nativeEvent as SubmitEvent).submitter?.getAttribute("value") === "submit";
      setMessage("");
      setError(undefined);
      if (submit && !(isDocument ? documentId : text.trim())) {
        showError(isDocument ? "Elige un documento guardado." : "Escribe tu respuesta.", true);
        return;
      }
      startTransition(async () => {
        try {
          const result = await saveInformation({ caseId, requestId: request.id, revision, submit,
            text: isDocument ? null : text, documentId: isDocument ? documentId || null : null });
          if ("error" in result) {
            showError(result.error, result.field);
            return;
          }
          setRevision(result.revision);
          if (submit) {
            setSubmitted(true);
            if (result.resumePending) {
              setResumeNotice(
                result.notice ??
                  "Tu respuesta quedó guardada, pero la reanudación automática está pendiente.",
              );
            }
            document.getElementById("datos-solicitados")?.focus();
            router.refresh();
          } else {
            setMessage("Borrador guardado. Puedes continuar más tarde.");
          }
        } catch {
          showError("No pudimos confirmar que se guardó tu respuesta. Vuelve a intentar con los mismos datos.");
        }
      });
    }}>
      <label htmlFor={inputId} className="block text-sm font-semibold">{isDocument ? "Documento para entregar" : "Tu respuesta"}</label>
      {isDocument ? (
        <select ref={documentControl} id={inputId} className="control aria-invalid:border-error" value={documentId}
          aria-disabled={pending} aria-invalid={!!error?.field} aria-describedby={error?.field ? `${inputId}-error` : undefined}
          onChange={(event) => { if (!pending) { setDocumentId(event.target.value); setError(undefined); } }}>
          <option value="">{files.length ? "Elige un documento" : "Aún no hay documentos guardados"}</option>
          {files.map((file) => <option key={file.id} value={file.id}>{file.file_name}</option>)}
        </select>
      ) : (
        <textarea ref={textControl} id={inputId} className="control min-h-28 aria-invalid:border-error" maxLength={2000}
          readOnly={pending} value={text} aria-invalid={!!error?.field} aria-describedby={error?.field ? `${inputId}-error` : undefined}
          onChange={(event) => { setText(event.target.value); setError(undefined); }} />
      )}
      {error && <p id={`${inputId}-error`} role="alert" className="text-sm text-error">{error.text}</p>}
      <div className="flex flex-col gap-2 sm:flex-row">
        <button value="submit" className="button button-primary" disabled={pending}>Entregar respuesta</button>
        <button value="draft" className="button button-secondary" disabled={pending}>Guardar borrador</button>
      </div>
      <p role="status" className="text-sm text-muted">{pending ? "Guardando…" : message}</p>
    </form>
  );
}
