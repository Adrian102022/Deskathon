import Link from "next/link";
import { notFound, redirect } from "next/navigation";
import { ArrowLeft, ArrowRight, Download, FileText } from "lucide-react";
import { ApprovalPreview } from "@/components/approval-preview";
import { CaseDocumentForm } from "@/components/case-document-form";
import { DetailList, Disclosure, Panel, StatusBadge } from "@/components/procedure-ui";
import { ProcedureTimeline } from "@/components/procedure-timeline";
import { resolveApprovalReview } from "@/features/cases/approval-review";
import { getCaseOverview, type StoredCaseFile } from "@/features/cases/overview";
import { caseLink, caseStatusLabels } from "@/features/cases/presentation";
import { isCaseStatus, type CaseStatus } from "@/features/cases/status";
import { BackendError, requireUuid } from "@/lib/supabase/errors";
import { getSession } from "@/lib/supabase/session";

type Search = Promise<{ caso?: string | string[]; adjuntos?: string | string[] }>;
export type { Search as CaseSearchParams };
type Overview = NonNullable<Awaited<ReturnType<typeof getCaseOverview>>>;

const eventLabels: Record<string, string> = {
  "case.created": "Se creó el expediente.",
  "case.status_changed": "Cambió el estado del expediente.",
  "document.ready": "Se guardó un documento.",
  "artifact.ready": "Se guardó un resultado.",
  "action.status_recorded": "Se actualizó una gestión del trámite.",
  "approval.requested": "Se pidió tu autorización.",
  "approval.status_recorded": "Se guardó tu decisión.",
};

const taskLabels: Record<string, string> = { pending: "Pendiente", running: "En curso", blocked: "Bloqueada", completed: "Completada", failed: "Fallida" };
const actionLabels: Record<string, string> = {
  pending: "Pendiente", awaiting_approval: "Por autorizar", executing: "En ejecución",
  confirmed: "Confirmada", failed: "Fallida", uncertain: "Resultado sin confirmar", cancelled: "Cancelada",
};

const dateFormat = new Intl.DateTimeFormat("es-MX", {
  dateStyle: "medium", timeStyle: "short", timeZone: "America/Mexico_City",
});
const sizeFormat = new Intl.NumberFormat("es-MX", { maximumFractionDigits: 1 });
const nextStep = {
  draft: "Guardamos tu solicitud como borrador. Puedes añadir los documentos que ya tengas.",
  planning: "Tu trámite está en la etapa de planificación.",
  researching: "Tu trámite está en la etapa de revisión de requisitos.",
  analyzing: "Tu trámite está en la etapa de revisión de datos y documentos.",
  awaiting_input: "El expediente está en espera de información. Revisa el seguimiento para ver qué se ha registrado.",
  preparing: "El expediente está en preparación.",
  awaiting_approval: "Revisa lo que se propone hacer antes de autorizarlo.",
  approved: "Tu decisión está registrada. La acción sigue pendiente de ejecución.",
  executing: "El estado del trámite indica que hay trabajo en curso.",
  verifying: "El trámite está en revisión. La confirmación final aparecerá cuando se verifique el resultado.",
  completed: "El expediente tiene un cierre verificado. Ya puedes consultar el resultado.",
  blocked: "El trámite está en pausa. Revisa el historial para consultar el último cambio.",
  failed: "El trámite terminó con un problema. El historial muestra los pasos registrados.",
} as const satisfies Record<CaseStatus, string>;

function filesSize(bytes: number) {
  if (bytes >= 1_000_000) return `${sizeFormat.format(bytes / 1_000_000)} MB`;
  if (bytes >= 1_000) return `${sizeFormat.format(bytes / 1_000)} KB`;
  return `${bytes} B`;
}

function CaseFiles({ files, caseId, kind, primaryId }: Readonly<{
  files: readonly StoredCaseFile[]; caseId: string; kind: "documents" | "artifacts"; primaryId?: string;
}>) {
  if (!files.length) return <p className="text-sm text-muted">Todavía no hay archivos disponibles.</p>;
  return (
    <ul className="divide-y divide-divider">
      {files.map((file) => (
        <li key={file.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
          <div className="min-w-0">
            <p className="wrap-anywhere text-sm font-semibold">{file.file_name}</p>
            <p className="text-xs text-muted">{filesSize(file.byte_size)}</p>
          </div>
          <a href={`/api/expedientes/${caseId}/archivos/${kind}/${file.id}`} className={`button ${file.id === primaryId ? "button-primary" : "button-secondary"}`}>
            <Download size={15} aria-hidden="true" /> Descargar<span className="sr-only"> {file.file_name}</span>
          </a>
        </li>
      ))}
    </ul>
  );
}

function Execution({ data, partialUpload }: Readonly<{ data: Overview; partialUpload: boolean }>) {
  const { record, tasks, actions, sources, activity, documents } = data;
  const status = caseStatusLabels[record.status];
  const destination = record.status === "awaiting_approval"
    ? { path: "/autorizacion", label: "Revisar autorización" }
    : record.status === "completed"
      ? { path: "/completado", label: "Ver resultado" }
      : record.status === "draft" || partialUpload
        ? { path: "/datos-faltantes", label: "Añadir documentos" }
        : null;

  return (
    <>
      <header className="space-y-3">
        <StatusBadge tone={status.tone}>{status.label}</StatusBadge>
        <h1>Seguimiento del trámite</h1>
        <p className="wrap-anywhere whitespace-pre-wrap text-muted">{record.request}</p>
      </header>
      <Panel className={`space-y-3 border-l-2 ${status.tone === "amber" ? "border-l-warning" : "border-l-primary"}`}>
        <h2>{destination ? "Tu siguiente paso" : "Qué está pasando"}</h2>
        <p className="text-muted">{nextStep[record.status]}</p>
        {partialUpload && (
          <p role="status" className="rounded-lg bg-warning-soft p-3 text-sm text-warning">
            Algunos archivos no se guardaron. Consulta cuáles están disponibles y vuelve a añadir los que faltan.
          </p>
        )}
        {destination && (
          <Link href={caseLink(destination.path, record.id)} className="button button-primary w-full sm:w-auto">
            {destination.label} <ArrowRight size={16} aria-hidden="true" />
          </Link>
        )}
      </Panel>
      <section className="space-y-4" aria-labelledby="historial">
        <h2 id="historial">Historial del trámite</h2>
        {activity.length ? (
          <ProcedureTimeline entries={activity.map((event) => {
            const state = event.kind === "case.status_changed" && isCaseStatus(event.detail.to)
              ? caseStatusLabels[event.detail.to] : undefined;
            return {
              id: event.id,
              title: eventLabels[event.kind] ?? "Actividad registrada",
              status: state,
              date: { iso: event.occurred_at, label: dateFormat.format(new Date(event.occurred_at)) },
            };
          })} />
        ) : <p className="text-muted">Todavía no hay actividad registrada.</p>}
      </section>
      {(documents.length > 0 || tasks.length > 0 || actions.length > 0 || sources.length > 0) && (
        <section aria-label="Más detalles del trámite">
          {documents.length > 0 && (
            <Disclosure title="Documentos de respaldo">
              <CaseFiles files={documents} caseId={record.id} kind="documents" />
            </Disclosure>
          )}
          {tasks.length > 0 && (
            <Disclosure title="Trabajo registrado">
              <ul className="divide-y divide-divider">{tasks.map((task) => (
                <li key={task.id} className="flex flex-wrap items-start justify-between gap-2 py-2 text-sm">
                  <span className="min-w-0 wrap-anywhere">{task.objective}</span>
                  <StatusBadge tone="neutral">{taskLabels[task.status] ?? "Estado registrado"}</StatusBadge>
                </li>
              ))}</ul>
            </Disclosure>
          )}
          {actions.length > 0 && (
            <Disclosure title="Gestiones previstas y realizadas">
              <ul className="space-y-3 text-sm">{actions.map((action) => (
                <li key={action.id} className="wrap-anywhere">
                  {action.description}<p className="text-muted">{actionLabels[action.status] ?? "Estado registrado"}</p>
                </li>
              ))}</ul>
            </Disclosure>
          )}
          {sources.length > 0 && (
            <Disclosure title="Fuentes consultadas">
              <ul className="space-y-3 text-sm">{sources.map((source) => (
                <li key={source.id} className="wrap-anywhere">
                  {source.title}<p className="text-muted">{source.publisher} · {source.verified_at ? "Verificada" : "Por verificar"}</p>
                </li>
              ))}</ul>
            </Disclosure>
          )}
        </section>
      )}
    </>
  );
}

function Approvals({ data }: Readonly<{ data: Overview }>) {
  const requests = data.approvals.flatMap((approval) => {
    const action = data.actions.find((item) => item.id === approval.action_id && item.revision === approval.action_revision);
    if (!action) return [];
    const expired = Date.parse(approval.expires_at) <= data.checkedAt;
    const actionable = !expired && approval.status === "pending" && data.record.status === "awaiting_approval"
      && action.status === "awaiting_approval";
    return [{ action, approval, actionable, expired }];
  });
  const current = requests.find(({ actionable }) => actionable);
  const others = requests.filter((request) => request !== current);
  const review = current ? resolveApprovalReview(current.action.input, data) : null;

  return (
    <>
      <header className="space-y-2">
        <h1>Autorizaciones</h1>
        <p className="text-muted">Revisa qué se propone hacer y a quién va dirigido antes de decidir.</p>
      </header>
      {!requests.length && <Panel><p className="text-muted">Este expediente todavía no tiene solicitudes de autorización.</p></Panel>}
      {current && (
        <>
          <Panel className="space-y-4">
            <StatusBadge tone="amber">Necesita tu decisión</StatusBadge>
            <h2>Qué se hará</h2>
            <p className="wrap-anywhere whitespace-pre-wrap">{current.action.description}</p>
            <DetailList columns={2} items={[
              { label: "Destinatario", value: current.action.target },
              { label: "Puedes decidir hasta", value: dateFormat.format(new Date(current.approval.expires_at)) },
            ]} />
            {review ? (
              <div className="space-y-4 border-t border-divider pt-4">
                <h3 className="font-semibold">Datos que se usarán</h3>
                {Object.keys(review.fields).length > 0 ? (
                  <DetailList columns={2} items={Object.entries(review.fields).map(([label, value]) => ({
                    label,
                    value: value === null || value === "" ? "Vacío" : typeof value === "boolean" ? (value ? "Sí" : "No") : String(value),
                  }))} />
                ) : <p className="text-sm text-muted">Esta acción no incluye campos de datos.</p>}
                <h3 className="font-semibold">Archivos incluidos</h3>
                {review.attachments.length ? (
                  <ul className="divide-y divide-divider">
                    {review.attachments.map(({ kind, file }) => (
                      <li key={`${kind}-${file.id}`}>
                        <a className="button button-quiet min-h-11 max-w-full justify-start px-1 text-left text-primary" href={`/api/expedientes/${data.record.id}/archivos/${kind}/${file.id}`}>
                          <FileText size={16} className="shrink-0" aria-hidden="true" />
                          <span className="min-w-0 wrap-anywhere">Descargar {file.file_name}</span>
                        </a>
                      </li>
                    ))}
                  </ul>
                ) : <p className="text-sm text-muted">Esta acción no tiene archivos adjuntos.</p>}
              </div>
            ) : (
              <p className="rounded-lg bg-warning-soft p-3 text-sm text-warning">Aún faltan datos o archivos para revisar la acción completa. Podrás autorizarla cuando estén disponibles.</p>
            )}
          </Panel>
          <ApprovalPreview key={current.approval.id} reviewAvailable={!!review} binding={{
            caseId: data.record.id, actionId: current.action.id, revision: current.action.revision, approvalId: current.approval.id,
          }} />
        </>
      )}
      {others.length > 0 && (
        <section className="space-y-3" aria-label="Historial de autorizaciones">
          <h2>{current ? "Otras solicitudes" : "Solicitudes registradas"}</h2>
          {others.map(({ action, approval, expired }) => (
            <Disclosure key={approval.id} title={`${approval.status === "approved" ? "Autorizada" : approval.status === "rejected" ? "Rechazada" : expired ? "Vencida" : "Pendiente"} · ${action.target}`}>
              <p className="text-sm text-muted wrap-anywhere">{action.description}</p>
              {approval.decided_at && <p className="mt-2 text-sm text-muted">{dateFormat.format(new Date(approval.decided_at))}</p>}
              {approval.status === "approved" && action.status === "awaiting_approval" && <p className="mt-2 text-sm text-muted">Decisión guardada. La acción sigue pendiente de ejecución.</p>}
            </Disclosure>
          ))}
        </section>
      )}
    </>
  );
}

export async function LiveCase({ view, searchParams }: Readonly<{
  view: "execution" | "documents" | "approval" | "result"; searchParams: Search;
}>) {
  const session = await getSession();
  if (!session) redirect("/acceso");
  const params = await searchParams;
  if (!params.caso) redirect("/");
  let id: string;
  try {
    id = requireUuid(params.caso);
  } catch (error) {
    if (error instanceof BackendError) notFound();
    throw error;
  }
  const data = await getCaseOverview(session, id);
  if (!data) notFound();

  if (view === "execution") {
    return <div className="page-frame space-y-8"><Execution data={data} partialUpload={params.adjuntos === "pendientes"} /></div>;
  }

  const completionSource = data.sources.find((source) => source.id === data.record.completionSourceId);
  const isComplete = data.record.status === "completed";
  const receipt = isComplete ? data.artifacts.find(({ kind }) => kind === "receipt") : undefined;
  const otherArtifacts = data.artifacts.filter(({ id }) => id !== receipt?.id);
  return (
    <div className="page-frame space-y-6">
      <Link href={caseLink("/ejecucion", id)} className="button button-quiet px-0 text-primary">
        <ArrowLeft size={16} aria-hidden="true" /> Volver al expediente
      </Link>
      {view === "documents" && (
        <>
          <header className="space-y-2">
            <StatusBadge tone={caseStatusLabels[data.record.status].tone}>{caseStatusLabels[data.record.status].label}</StatusBadge>
            <h1>Documentos del trámite</h1>
            <p className="text-muted">Añade los archivos que ya tienes. Desde aquí también puedes descargar los documentos guardados.</p>
          </header>
          <CaseDocumentForm caseId={id} />
          <Panel className="space-y-3">
            <h2>Archivos guardados</h2>
            <CaseFiles files={data.documents} caseId={id} kind="documents" />
          </Panel>
        </>
      )}
      {view === "approval" && <Approvals data={data} />}
      {view === "result" && (
        <>
          <Panel className="space-y-3 sm:p-8">
            <StatusBadge tone={caseStatusLabels[data.record.status].tone}>{caseStatusLabels[data.record.status].label}</StatusBadge>
            <h1>{isComplete ? "Resultado del trámite" : "Resultado pendiente"}</h1>
            <p className="wrap-anywhere whitespace-pre-wrap text-muted">
              {isComplete ? completionSource?.verification_note ?? "El cierre de este expediente está verificado." : nextStep[data.record.status]}
            </p>
            {receipt && (
              <div className="border-t border-divider pt-2">
                <CaseFiles files={[receipt]} caseId={id} kind="artifacts" primaryId={receipt.id} />
              </div>
            )}
          </Panel>
          {completionSource && data.record.completedAt && (
            <Disclosure title="Cómo se verificó el cierre">
              <DetailList items={[
                { label: "Fuente verificada", value: completionSource.title },
                { label: "Emisor", value: completionSource.publisher },
                { label: "Fecha de cierre", value: dateFormat.format(new Date(data.record.completedAt)) },
              ]} />
            </Disclosure>
          )}
          {(otherArtifacts.length > 0 || !receipt) && (
            <Panel className="space-y-3">
              <h2>{receipt ? "Otros documentos" : "Archivos disponibles"}</h2>
              <CaseFiles files={otherArtifacts} caseId={id} kind="artifacts" />
            </Panel>
          )}
        </>
      )}
    </div>
  );
}
