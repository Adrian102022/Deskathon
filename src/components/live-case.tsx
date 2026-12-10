import Link from "next/link";
import { notFound, redirect } from "next/navigation";
import { ArrowLeft, ArrowRight, Download, FileText } from "lucide-react";
import { ApprovalPreview } from "@/components/approval-preview";
import { ApprovalDocument } from "@/components/approval-document";
import { CaseDocumentForm } from "@/components/case-document-form";
import { CaseInformation } from "@/components/case-information";
import { DetailList, Disclosure, Panel, StatusBadge } from "@/components/procedure-ui";
import { ProcedureTimeline } from "@/components/procedure-timeline";
import { resolveApprovalReview } from "@/features/cases/approval-review";
import { getCaseOverview, type StoredCaseFile } from "@/features/cases/overview";
import { caseLink, caseStatusLabels, caseTitle } from "@/features/cases/presentation";
import { describeDelivery } from "@/features/cases/result";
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
  "information.requested": "Se solicitó información para continuar.",
  "information.submitted": "Se guardó una respuesta a la solicitud de información.",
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
  awaiting_input: "El trámite está en espera de información.",
  preparing: "El expediente está en preparación.",
  awaiting_approval: "Revisa lo que se propone hacer antes de autorizarlo.",
  approved: "Tu decisión está registrada. La acción sigue pendiente de ejecución.",
  executing: "El estado del trámite indica que hay trabajo en curso.",
  verifying: "El trámite está en revisión. La confirmación final aparecerá cuando se verifique el resultado.",
  completed: "El expediente tiene un cierre verificado. Ya puedes consultar el resultado.",
  blocked: "El trámite está en pausa. Revisa el historial para consultar el último cambio.",
  failed: "El trámite terminó con un problema. El historial muestra los pasos registrados.",
} as const satisfies Record<CaseStatus, string>;

function describeEvent(event: Overview["activity"][number]) {
  if (event.kind === "case.status_changed" && isCaseStatus(event.detail.to)) {
    return `El estado cambió a «${caseStatusLabels[event.detail.to].label}».`;
  }
  if (event.kind === "approval.status_recorded" && event.detail.status === "approved") return "Se registró tu autorización.";
  if (event.kind === "approval.status_recorded" && event.detail.status === "rejected") return "Se registró tu rechazo.";
  return eventLabels[event.kind] ?? "Se registró una actualización.";
}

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
  const { record, tasks, actions, sources, activity, documents, approvals, artifacts } = data;
  const status = caseStatusLabels[record.status];
  const latest = activity[0];
  const title = caseTitle(record.request);
  const currentApproval = approvalRequests(data).find(({ actionable }) => actionable);
  const awaitingInformation = record.status === "awaiting_input";
  const informationNeeded = awaitingInformation && data.informationRequests.some(({ submitted_at }) => !submitted_at);
  const { completion, receipts } = describeDelivery(record, sources, artifacts);
  const destination = currentApproval
    ? { path: "#revision-autorizacion", label: "Revisar qué se autoriza" }
    : informationNeeded
      ? { path: "#datos-solicitados", label: "Responder la solicitud" }
      : completion || receipts.length
        ? { path: "/completado", label: completion ? "Consultar el resultado" : "Consultar el comprobante" }
      : record.status === "draft" || partialUpload
        ? { path: "/datos-faltantes", label: "Añadir documentos" }
        : null;

  let description: string = nextStep[record.status];
  if (record.status === "awaiting_approval" && !currentApproval) description = "Ahora mismo no hay una autorización disponible para decidir.";
  if (awaitingInformation) {
    description = informationNeeded ? "Revisa qué información hace falta y por qué. Puedes guardar tu respuesta y volver más tarde."
      : data.informationRequests.length ? "Tus respuestas quedaron registradas. Aquí aparecerá cualquier solicitud nueva."
        : "El trámite está en espera de información. Todavía no hay una pregunta que puedas responder.";
  }

  return (
    <>
      <header className="space-y-3">
        <p className="text-sm font-semibold text-muted">{status.label}</p>
        <h1 className="wrap-anywhere">{title}</h1>
      </header>
      <section className="space-y-3 rounded-lg border-l-2 border-primary bg-panel p-4 sm:p-6" aria-labelledby="estado-autorizacion">
        <h2 id="estado-autorizacion" tabIndex={-1}>{destination ? "Tu siguiente paso" : "Estado del trámite"}</h2>
        <p className="text-muted">{description}</p>
        {partialUpload && (
          <p role="status" className="rounded-lg bg-warning-soft p-3 text-sm text-warning">
            Algunos archivos no se guardaron. Consulta cuáles están disponibles y vuelve a añadir los que faltan.
          </p>
        )}
        {destination && (
          <Link href={destination.path.startsWith("#") ? destination.path : caseLink(destination.path, record.id)} className="button button-primary w-full sm:w-auto">
            {destination.label} <ArrowRight size={16} aria-hidden="true" />
          </Link>
        )}
      </section>
      {currentApproval && <CurrentApproval data={data} request={currentApproval} />}
      <CaseInformation caseId={record.id} requests={data.informationRequests} files={documents} canRespond={awaitingInformation} allowUpload />
      <section className="space-y-2" aria-labelledby="ultimo-avance">
        <h2 id="ultimo-avance">Último avance registrado</h2>
        {latest ? (
          <div className="flex flex-wrap items-baseline justify-between gap-x-5 gap-y-1">
            <p>{describeEvent(latest)}</p>
            <time dateTime={latest.occurred_at} className="text-sm text-muted">{dateFormat.format(new Date(latest.occurred_at))}</time>
          </div>
        ) : <p className="text-muted">Todavía no hay actividad registrada.</p>}
      </section>
      <section aria-label="Detalles del trámite">
        {title !== record.request.trim() && (
          <Disclosure title="Solicitud original">
            <p className="wrap-anywhere whitespace-pre-wrap text-muted">{record.request}</p>
          </Disclosure>
        )}
        <Disclosure title={documents.length ? `Documentos (${documents.length})` : "Documentos"}>
          <CaseFiles files={documents} caseId={record.id} kind="documents" />
          {destination?.path !== "/datos-faltantes" && (
            <Link href={caseLink("/datos-faltantes", record.id)} className="button button-secondary mt-3">Gestionar documentos</Link>
          )}
        </Disclosure>
        {activity.length > 0 && (
          <Disclosure title="Historial del trámite">
            <ProcedureTimeline entries={activity.map((event) => ({
              id: event.id,
              title: describeEvent(event),
              date: { iso: event.occurred_at, label: dateFormat.format(new Date(event.occurred_at)) },
            }))} />
          </Disclosure>
        )}
        {tasks.length > 0 && (
          <Disclosure title="Trabajo registrado">
            <ul className="divide-y divide-divider">{tasks.map((task) => (
              <li key={task.id} className="flex flex-wrap items-start justify-between gap-2 py-2 text-sm">
                <span className="min-w-0 wrap-anywhere">{task.objective}</span>
                <span className="text-muted">{taskLabels[task.status] ?? "Estado registrado"}</span>
              </li>
            ))}</ul>
          </Disclosure>
        )}
        {actions.length > 0 && (
          <Disclosure title="Gestiones del trámite">
            <ul className="space-y-3 text-sm">{actions.map((action) => (
              <li key={action.id} className="wrap-anywhere">
                {action.description}<p className="text-muted">{actionLabels[action.status] ?? "Estado registrado"}</p>
              </li>
            ))}</ul>
            {approvals.length > 0 && (
              <Link href={caseLink("/autorizacion", record.id)} className="button button-secondary mt-3">Consultar autorizaciones</Link>
            )}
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
        {artifacts.length > 0 && destination?.path !== "/completado" && (
          <Disclosure title="Archivos de resultado">
            <CaseFiles files={artifacts} caseId={record.id} kind="artifacts" />
          </Disclosure>
        )}
      </section>
    </>
  );
}

function approvalRequests(data: Overview) {
  return data.approvals.flatMap((approval) => {
    const action = data.actions.find((item) => item.id === approval.action_id && item.revision === approval.action_revision);
    if (!action) return [];
    const expired = Date.parse(approval.expires_at) <= data.checkedAt;
    const actionable = !expired && approval.status === "pending" && data.record.status === "awaiting_approval"
      && action.status === "awaiting_approval";
    return [{ action, approval, actionable, expired }];
  });
}

const consequencesByEffect = {
  irreversible: "Una vez ejecutada, ExpedIA no podrá deshacer esta acción.",
  reversible: "La acción es reversible. El permiso solo cubre lo que figura en esta revisión.",
  read_only: "La acción es de consulta. El permiso solo permite consultar los datos de esta revisión.",
};

function CurrentApproval({ data, request }: Readonly<{
  data: Overview; request: ReturnType<typeof approvalRequests>[number];
}>) {
  const { action, approval } = request;
  const review = resolveApprovalReview(action.input, data);

  return (
    <ApprovalDocument
      status="Necesita tu decisión"
      action={action.description}
      recipient={action.target}
      deadline={dateFormat.format(new Date(approval.expires_at))}
      consequences={consequencesByEffect[action.effect]}
      fields={review ? Object.entries(review.fields).map(([label, value]) => ({
        label,
        value: value === null || value === "" ? "Vacío" : typeof value === "boolean" ? (value ? "Sí" : "No") : String(value),
      })) : undefined}
      attachments={review ? (
        review.attachments.length ? (
          <ul className="divide-y divide-divider">
            {review.attachments.map(({ kind, file }) => (
              <li key={`${kind}-${file.id}`}>
                <a className="button button-quiet max-w-full justify-start px-1 text-left text-primary" href={`/api/expedientes/${data.record.id}/archivos/${kind}/${file.id}`}>
                  <FileText size={16} className="shrink-0" aria-hidden="true" />
                  <span className="min-w-0 wrap-anywhere">Descargar {file.file_name}</span>
                </a>
              </li>
            ))}
          </ul>
        ) : <p className="text-sm text-muted">Esta acción no tiene archivos adjuntos.</p>
      ) : undefined}
    >
      {!review && (
        <p className="mb-4 rounded-lg bg-warning-soft p-3 text-sm text-warning">
          Faltan datos o archivos para revisar la acción completa. Podrás autorizarla cuando estén disponibles.
        </p>
      )}
      <ApprovalPreview key={approval.id} reviewAvailable={!!review} binding={{
        caseId: data.record.id, actionId: action.id, revision: action.revision, approvalId: approval.id,
      }} />
    </ApprovalDocument>
  );
}

function Approvals({ data }: Readonly<{ data: Overview }>) {
  const requests = approvalRequests(data);
  const current = requests.find(({ actionable }) => actionable);
  const others = requests.filter((request) => request !== current);

  return (
    <>
      <header className="space-y-2">
        <h1 id="estado-autorizacion" tabIndex={-1}>Autorizaciones</h1>
        <p className="text-muted">Aquí puedes revisar qué se propone hacer y consultar las decisiones registradas.</p>
      </header>
      {!requests.length && <p className="text-muted">Este trámite todavía no tiene solicitudes de autorización.</p>}
      {current && <CurrentApproval data={data} request={current} />}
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
          <CaseInformation caseId={id} requests={data.informationRequests} files={data.documents}
            canRespond={data.record.status === "awaiting_input"} allowUpload={false} />
          <Panel className="space-y-3">
            <h2>Archivos guardados</h2>
            <CaseFiles files={data.documents} caseId={id} kind="documents" />
          </Panel>
        </>
      )}
      {view === "approval" && <Approvals data={data} />}
      {view === "result" && <Delivery data={data} />}
    </div>
  );
}

function Delivery({ data }: Readonly<{ data: Overview }>) {
  const { record, sources, artifacts } = data;
  const { completion, receipts } = describeDelivery(record, sources, artifacts);
  const otherFiles = artifacts.filter((file) => !receipts.some((receipt) => receipt.file.id === file.id));

  return (
    <>
      <header className="space-y-3 border-b border-divider pb-5">
        <p className="wrap-anywhere text-sm font-semibold text-muted">{caseTitle(record.request)}</p>
        <h1>{completion ? "Cierre verificado" : receipts.length ? "Comprobante disponible" : "Resultado pendiente"}</h1>
        <p className="wrap-anywhere whitespace-pre-wrap text-muted">
          {completion ? completion.verification_note ?? "Consultamos la evidencia que respalda el cierre del expediente."
            : receipts.length ? "Puedes descargar el comprobante registrado. El estado del trámite y cualquier decisión oficial se consultan por separado."
              : "Todavía no hay un resultado final confirmado para este expediente."}
        </p>
      </header>
      {receipts.length > 0 && (
        <section className="space-y-2" aria-labelledby="comprobantes">
          <h2 id="comprobantes">Comprobantes de recepción</h2>
          {receipts.map(({ file, source, verifiedAt }, index) => (
            <div key={file.id} className="border-b border-divider py-2">
              <CaseFiles files={[file]} caseId={record.id} kind="artifacts" primaryId={index === 0 ? file.id : undefined} />
              <Disclosure title={`Evidencia de ${file.file_name}`}>
                <DetailList items={[{ label: "Fuente", value: source.title }, { label: "Emisor", value: source.publisher },
                  { label: "Fecha de verificación", value: dateFormat.format(new Date(verifiedAt)) }]} />
              </Disclosure>
            </div>
          ))}
        </section>
      )}
      {completion && record.completedAt && (
        <Disclosure title="Cómo se verificó el cierre">
          <DetailList items={[{ label: "Fuente", value: completion.title }, { label: "Emisor", value: completion.publisher },
            { label: "Fecha de cierre", value: dateFormat.format(new Date(record.completedAt)) }]} />
        </Disclosure>
      )}
      {otherFiles.length > 0 && (
        <Disclosure title={`Otros archivos disponibles (${otherFiles.length})`}>
          <CaseFiles files={otherFiles} caseId={record.id} kind="artifacts" />
        </Disclosure>
      )}
      {!completion && <p className="text-sm text-muted">Estado del trámite: {caseStatusLabels[record.status].label}.</p>}
    </>
  );
}
