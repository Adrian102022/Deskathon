import { CaseDocumentForm } from "@/components/case-document-form";
import { InformationResponseForm } from "@/components/information-response-form";
import { Disclosure } from "@/components/procedure-ui";
import type { InformationRequest } from "@/features/cases/information";
import type { StoredCaseFile } from "@/features/cases/overview";

export function CaseInformation({ caseId, requests, files, canRespond, allowUpload }: Readonly<{
  caseId: string; requests: readonly InformationRequest[]; files: readonly StoredCaseFile[];
  canRespond: boolean; allowUpload: boolean;
}>) {
  if (!requests.length) return null;
  const pending = requests.filter(({ submitted_at }) => !submitted_at);
  const submitted = requests.filter(({ submitted_at }) => submitted_at);

  return (
    <section className="scroll-mt-6 space-y-4" aria-labelledby="datos-solicitados">
      <h2 id="datos-solicitados" tabIndex={-1}>Información solicitada</h2>
      {canRespond && allowUpload && pending.some(({ response_kind }) => response_kind === "document") && (
        <Disclosure title="Añadir un archivo para responder"><CaseDocumentForm caseId={caseId} /></Disclosure>
      )}
      {canRespond && pending.map((request) => (
        <article key={request.id} className="space-y-3 border-t border-divider py-4" aria-labelledby={`pregunta-${request.id}`}>
          <h3 id={`pregunta-${request.id}`} className="wrap-anywhere text-lg font-semibold">{request.question}</h3>
          <p className="wrap-anywhere whitespace-pre-wrap text-muted">{request.reason}</p>
          <InformationResponseForm caseId={caseId} request={request} files={files} />
        </article>
      ))}
      {!canRespond && pending.length > 0 && <p className="text-muted">Las solicitudes pendientes se podrán responder cuando el trámite vuelva a estar en espera de información.</p>}
      {submitted.length > 0 && (
        <Disclosure title={`Respuestas entregadas (${submitted.length})`}>
          <ul className="divide-y divide-divider">
            {submitted.map((request) => (
              <li key={request.id} className="space-y-1 py-2">
                <p className="wrap-anywhere font-semibold">{request.question}</p>
                {request.response_text && <p className="wrap-anywhere whitespace-pre-wrap text-sm text-muted">{request.response_text}</p>}
                {request.document_id && (
                  <a href={`/api/expedientes/${caseId}/archivos/documents/${request.document_id}`} className="button button-quiet max-w-full justify-start px-0 text-left text-primary">
                    <span className="wrap-anywhere">Descargar {files.find(({ id }) => id === request.document_id)?.file_name ?? "documento entregado"}</span>
                  </a>
                )}
              </li>
            ))}
          </ul>
        </Disclosure>
      )}
    </section>
  );
}
