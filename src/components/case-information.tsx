import { CaseDocumentForm } from "@/components/case-document-form";
import { InformationResponseForm } from "@/components/information-response-form";
import { Disclosure, Panel, StatusBadge } from "@/components/procedure-ui";
import { ResumeRetryBanner } from "@/components/resume-retry-banner";
import type { InformationRequest } from "@/features/cases/information";
import type { StoredCaseFile } from "@/features/cases/overview";

export function CaseInformation({
  caseId,
  requests,
  files,
  canRespond,
  allowUpload,
}: Readonly<{
  caseId: string;
  requests: readonly InformationRequest[];
  files: readonly StoredCaseFile[];
  canRespond: boolean;
  allowUpload: boolean;
}>) {
  if (!requests.length) return null;
  const pending = requests.filter(({ submitted_at }) => !submitted_at);
  const submitted = requests.filter(({ submitted_at }) => submitted_at);

  return (
    <Panel className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="datos-solicitados" tabIndex={-1} className="scroll-mt-20">
          Información solicitada
        </h2>
        {pending.length > 0 && (
          <StatusBadge tone="amber">
            {pending.length} {pending.length === 1 ? "pendiente" : "pendientes"}
          </StatusBadge>
        )}
      </div>

      {canRespond && allowUpload && pending.some(({ response_kind }) => response_kind === "document") && (
        <Disclosure title="Añadir un archivo para responder">
          <CaseDocumentForm caseId={caseId} />
        </Disclosure>
      )}

      {canRespond &&
        pending.map((request) => (
          <article
            key={request.id}
            className="space-y-3 rounded-xl border border-divider bg-tint/60 p-4"
            aria-labelledby={`pregunta-${request.id}`}
          >
            <h3 id={`pregunta-${request.id}`} className="wrap-anywhere text-base font-semibold text-ink">
              {request.question}
            </h3>
            <p className="wrap-anywhere whitespace-pre-wrap text-sm text-muted">{request.reason}</p>
            <InformationResponseForm caseId={caseId} request={request} files={files} />
          </article>
        ))}

      {canRespond && pending.length === 0 && submitted.length > 0 && (
        <ResumeRetryBanner
          caseId={caseId}
          initialNotice="Tu respuesta ya quedó guardada, pero el trámite todavía espera reanudarse."
        />
      )}

      {!canRespond && pending.length > 0 && (
        <p className="text-sm text-muted">
          Las solicitudes pendientes se podrán responder cuando el trámite vuelva a estar en espera de información.
        </p>
      )}

      {submitted.length > 0 && (
        <Disclosure title={`Respuestas entregadas (${submitted.length})`}>
          <ul className="divide-y divide-divider">
            {submitted.map((request) => (
              <li key={request.id} className="space-y-1 py-2.5">
                <p className="wrap-anywhere text-sm font-semibold text-ink">{request.question}</p>
                {request.response_text && (
                  <p className="wrap-anywhere whitespace-pre-wrap text-sm text-muted">{request.response_text}</p>
                )}
                {request.document_id && (
                  <a
                    href={`/api/expedientes/${caseId}/archivos/documents/${request.document_id}`}
                    className="button button-quiet max-w-full justify-start px-0 text-left text-primary"
                  >
                    <span className="wrap-anywhere">
                      Descargar {files.find(({ id }) => id === request.document_id)?.file_name ?? "documento entregado"}
                    </span>
                  </a>
                )}
              </li>
            ))}
          </ul>
        </Disclosure>
      )}
    </Panel>
  );
}
