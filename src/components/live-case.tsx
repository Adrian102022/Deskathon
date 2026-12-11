import Link from "next/link";
import { notFound, redirect } from "next/navigation";
import { ArrowLeft, Download, FileCheck2, FileText, FolderOpen, ShieldCheck } from "lucide-react";
import { ApprovalPreview } from "@/components/approval-preview";
import { ApprovalDocument } from "@/components/approval-document";
import { CaseDocumentForm } from "@/components/case-document-form";
import { CaseEventStream } from "@/components/case-event-stream";
import { CaseInformation } from "@/components/case-information";
import { ExecutionMonitor } from "@/components/execution-monitor";
import { DetailList, Disclosure, Panel, StatusBadge, type StatusTone } from "@/components/procedure-ui";
import { ProcedureTimeline } from "@/components/procedure-timeline";
import { resolveApprovalReview } from "@/features/cases/approval-review";
import { getCaseOverview, type StoredCaseFile } from "@/features/cases/overview";
import { caseLink, caseProgress, caseStatusLabels, caseTitle } from "@/features/cases/presentation";
import { describeDelivery } from "@/features/cases/result";
import { engineBaseUrlFromEnv } from "@/lib/engine/resume";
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

const taskStatusMap: Record<string, { label: string; tone: StatusTone }> = {
  pending: { label: "Pendiente", tone: "neutral" },
  running: { label: "En curso", tone: "cyan" },
  blocked: { label: "En pausa", tone: "amber" },
  completed: { label: "Completada", tone: "green" },
  failed: { label: "Con incidencia", tone: "amber" },
};

const actionLabels: Record<string, string> = {
  pending: "Pendiente",
  awaiting_approval: "Por autorizar",
  executing: "En ejecución",
  confirmed: "Confirmada",
  failed: "Fallida",
  uncertain: "Resultado sin confirmar",
  cancelled: "Cancelada",
};

const dateFormat = new Intl.DateTimeFormat("es-MX", {
  dateStyle: "medium",
  timeStyle: "short",
  timeZone: "America/Mexico_City",
});
const timeFormat = new Intl.DateTimeFormat("es-MX", {
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
  timeZone: "America/Mexico_City",
});
const sizeFormat = new Intl.NumberFormat("es-MX", { maximumFractionDigits: 1 });

const nextStep = {
  draft: "Guardamos tu solicitud como borrador. Puedes añadir los documentos que ya tengas.",
  planning: "Tu trámite está en la etapa de planificación inicial.",
  researching: "Tu trámite está en la etapa de revisión de requisitos.",
  analyzing: "Tu trámite está en la etapa de revisión de datos y documentos.",
  awaiting_input: "El trámite está en espera de información para poder continuar.",
  preparing: "El expediente está en preparación para su revisión.",
  awaiting_approval: "Revisa lo que se propone hacer antes de autorizarlo.",
  approved: "Tu decisión está registrada. La acción sigue pendiente de ejecución.",
  executing: "El estado del trámite indica que hay una gestión en curso.",
  verifying: "El trámite está en revisión. La confirmación final aparecerá cuando se verifique el resultado.",
  completed: "El expediente tiene un cierre verificado. Ya puedes consultar el resultado.",
  blocked: "El trámite está en pausa. Revisa el historial para consultar el último cambio.",
  failed: "El trámite terminó con un problema. El historial muestra los pasos registrados.",
} as const satisfies Record<CaseStatus, string>;

function describeEvent(event: Overview["activity"][number]) {
  if (event.kind.startsWith("agent.") && typeof event.detail.summary === "string") return event.detail.summary;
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

function buildLifecycleMilestones(status: CaseStatus) {
  const order: CaseStatus[] = [
    "draft",
    "planning",
    "researching",
    "analyzing",
    "awaiting_input",
    "preparing",
    "awaiting_approval",
    "approved",
    "executing",
    "verifying",
    "completed",
  ];
  const currentIdx = order.indexOf(status);

  const phases = [
    { id: "intake", title: "Registro de solicitud", at: 0 },
    { id: "requirements", title: "Revisión de requisitos y documentos", at: 2 },
    { id: "input", title: "Datos adicionales", at: 4 },
    { id: "approval", title: "Revisión y autorización previa", at: 6 },
    { id: "completion", title: "Verificación y entrega de resultado", at: 10 },
  ] as const;

  return phases.map((phase) => {
    if (status === "completed") {
      return { id: phase.id, title: phase.title, status: { label: "Completada", tone: "green" as StatusTone } };
    }
    if (status === "blocked" || status === "failed") {
      const done = phase.at <= 1;
      return {
        id: phase.id,
        title: phase.title,
        status: done
          ? { label: "Registrada", tone: "neutral" as StatusTone }
          : { label: status === "blocked" ? "En pausa" : "Detenida", tone: "amber" as StatusTone },
      };
    }
    if (currentIdx > phase.at) {
      return { id: phase.id, title: phase.title, status: { label: "Completada", tone: "green" as StatusTone } };
    }
    if (currentIdx === phase.at || (currentIdx > phase.at - 2 && currentIdx < phase.at)) {
      const userTurn = status === "awaiting_input" || status === "awaiting_approval" || status === "draft";
      return {
        id: phase.id,
        title: phase.title,
        status: userTurn
          ? { label: "Te toca", tone: "amber" as StatusTone }
          : { label: "Etapa actual", tone: "cyan" as StatusTone },
      };
    }
    return { id: phase.id, title: phase.title, status: { label: "Pendiente", tone: "neutral" as StatusTone } };
  });
}

function CaseFiles({
  files,
  caseId,
  kind,
  primaryId,
}: Readonly<{
  files: readonly StoredCaseFile[];
  caseId: string;
  kind: "documents" | "artifacts";
  primaryId?: string;
}>) {
  if (!files.length) return <p className="text-sm text-muted">Todavía no hay archivos disponibles.</p>;
  return (
    <ul className="divide-y divide-divider">
      {files.map((file) => (
        <li key={file.id} className="flex flex-wrap items-center justify-between gap-2 py-2.5">
          <div className="min-w-0">
            <p className="wrap-anywhere text-sm font-semibold text-ink">{file.file_name}</p>
            <p className="font-mono text-xs tabular-nums text-muted">{filesSize(file.byte_size)}</p>
          </div>
          <a
            href={`/api/expedientes/${caseId}/archivos/${kind}/${file.id}`}
            className={`button min-h-10 ${file.id === primaryId ? "button-primary" : "button-secondary"}`}
          >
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
  const progress = caseProgress(record.status);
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
  if (record.status === "awaiting_approval" && !currentApproval) {
    description = "Ahora mismo no hay una autorización disponible para decidir.";
  }
  if (awaitingInformation) {
    description = informationNeeded
      ? "Revisa qué información hace falta y por qué. Puedes guardar tu respuesta y volver más tarde."
      : data.informationRequests.length
        ? "Tus respuestas quedaron registradas. Aquí aparecerá cualquier solicitud nueva."
        : "El trámite está en espera de información. Todavía no hay una pregunta que puedas responder.";
  }

  const activityEntries = tasks.length > 0
    ? tasks.map((task) => ({
        id: task.id,
        title: task.objective,
        status: taskStatusMap[task.status] ?? { label: "Registrada", tone: "neutral" as StatusTone },
      }))
    : buildLifecycleMilestones(record.status);

  const visibleHistory = activity.slice(0, 5);
  const olderHistory = activity.slice(5);

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-2">
        <Link href="/#mis-tramites" className="button button-quiet min-h-10 px-2 text-primary">
          <ArrowLeft size={16} aria-hidden="true" />
          <span>Mis trámites</span>
        </Link>
        <span className="font-mono text-xs tabular-nums text-muted">
          Etapa {progress.step} de {progress.total}
        </span>
      </div>

      <ExecutionMonitor
        title={title}
        objective={description}
        statusLabel={status.label}
        statusTone={status.tone}
        percent={progress.percent}
        stepLabel={`Progreso del trámite · Paso ${progress.step} de ${progress.total}`}
        active={progress.active}
        canPause={record.status !== "completed" && record.status !== "failed"}
        nextAction={
          destination
            ? {
                href: destination.path.startsWith("#") ? destination.path : caseLink(destination.path, record.id),
                label: destination.label,
              }
            : undefined
        }
        warningMessage={
          partialUpload
            ? "Algunos archivos no se guardaron. Consulta cuáles están disponibles y vuelve a añadir los que faltan."
            : undefined
        }
      />

      {currentApproval && <CurrentApproval data={data} request={currentApproval} />}

      <CaseInformation
        caseId={record.id}
        requests={data.informationRequests}
        files={documents}
        canRespond={awaitingInformation}
        allowUpload
      />

      <div className="grid gap-6 lg:grid-cols-2">
        <Panel className="space-y-4">
          <div className="flex items-center justify-between gap-2">
            <h2>Actividades del asistente</h2>
            <span className="text-xs text-muted">{tasks.length > 0 ? `${tasks.length} tareas` : "Etapas"}</span>
          </div>
          <ProcedureTimeline entries={activityEntries} />
        </Panel>

        <Panel className="space-y-4">
          <div className="flex items-center justify-between gap-2">
            <h2 id="ultimo-avance">Historial de acciones</h2>
            {activity.length > 0 && (
              <span className="font-mono text-xs tabular-nums text-muted">{activity.length} eventos</span>
            )}
          </div>
          {visibleHistory.length > 0 ? (
            <div className="space-y-3">
              <ul className="divide-y divide-divider">
                {visibleHistory.map((event) => (
                  <li key={event.id} className="flex items-baseline justify-between gap-3 py-2.5 text-sm first:pt-0 last:pb-0">
                    <span className="min-w-0 wrap-anywhere text-ink">{describeEvent(event)}</span>
                    <time dateTime={event.occurred_at} className="shrink-0 font-mono text-xs tabular-nums text-muted">
                      {timeFormat.format(new Date(event.occurred_at))}
                    </time>
                  </li>
                ))}
              </ul>
              {olderHistory.length > 0 && (
                <Disclosure title={`Ver historial anterior (${olderHistory.length})`}>
                  <ProcedureTimeline
                    entries={olderHistory.map((event) => ({
                      id: event.id,
                      title: describeEvent(event),
                      date: { iso: event.occurred_at, label: dateFormat.format(new Date(event.occurred_at)) },
                    }))}
                  />
                </Disclosure>
              )}
            </div>
          ) : (
            <p className="text-sm text-muted">Todavía no hay actividad registrada en este expediente.</p>
          )}
        </Panel>
      </div>

      <section aria-labelledby="resultados-documentos" className="space-y-4">
        <h2 id="resultados-documentos">Resultados y documentos</h2>
        <div className="grid gap-4 sm:grid-cols-2">
          <Panel className="space-y-3">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-sm font-semibold text-ink">
                <FolderOpen size={17} className="text-primary" aria-hidden="true" />
                <span>Documentos del trámite</span>
              </div>
              <span className="font-mono text-xs tabular-nums text-muted">{documents.length}</span>
            </div>
            <CaseFiles files={documents} caseId={record.id} kind="documents" />
            {destination?.path !== "/datos-faltantes" && (
              <Link href={caseLink("/datos-faltantes", record.id)} className="button button-secondary w-full sm:w-auto">
                Gestionar documentos
              </Link>
            )}
          </Panel>

          <Panel className="space-y-3">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-sm font-semibold text-ink">
                <FileCheck2 size={17} className={completion ? "text-success" : "text-cyan"} aria-hidden="true" />
                <span>Comprobantes y cierre</span>
              </div>
              <span className="font-mono text-xs tabular-nums text-muted">{artifacts.length}</span>
            </div>
            {artifacts.length > 0 ? (
              <CaseFiles files={artifacts} caseId={record.id} kind="artifacts" />
            ) : (
              <p className="text-sm text-muted">
                {completion
                  ? "El cierre está verificado. Consulta el detalle completo en la vista de resultado."
                  : "Aquí aparecerán los comprobantes verificados cuando estén disponibles."}
              </p>
            )}
            {(completion || receipts.length > 0 || destination?.path === "/completado") && (
              <Link href={caseLink("/completado", record.id)} className="button button-secondary w-full sm:w-auto">
                Ver resultado completo
              </Link>
            )}
          </Panel>
        </div>
      </section>

      {(title !== record.request.trim() || actions.length > 0 || sources.length > 0 || approvals.length > 0) && (
        <Panel className="space-y-1">
          <h2 className="mb-2 text-sm font-semibold">Detalles adicionales del expediente</h2>
          {title !== record.request.trim() && (
            <Disclosure title="Solicitud original">
              <p className="wrap-anywhere whitespace-pre-wrap text-sm text-muted">{record.request}</p>
            </Disclosure>
          )}
          {actions.length > 0 && (
            <Disclosure title={`Gestiones registradas (${actions.length})`}>
              <ul className="space-y-3 text-sm">
                {actions.map((action) => (
                  <li key={action.id} className="wrap-anywhere">
                    <p className="font-medium text-ink">{action.description}</p>
                    <p className="text-xs text-muted">{actionLabels[action.status] ?? "Estado registrado"}</p>
                  </li>
                ))}
              </ul>
              {approvals.length > 0 && (
                <Link href={caseLink("/autorizacion", record.id)} className="button button-secondary mt-3">
                  <ShieldCheck size={15} aria-hidden="true" />
                  <span>Consultar autorizaciones</span>
                </Link>
              )}
            </Disclosure>
          )}
          {sources.length > 0 && (
            <Disclosure title={`Fuentes consultadas (${sources.length})`}>
              <ul className="space-y-3 text-sm">
                {sources.map((source) => (
                  <li key={source.id} className="wrap-anywhere">
                    <p className="font-medium text-ink">{source.title}</p>
                    <p className="text-xs text-muted">
                      {source.publisher} · {source.verified_at ? "Verificada" : "Por verificar"}
                    </p>
                  </li>
                ))}
              </ul>
            </Disclosure>
          )}
        </Panel>
      )}
    </div>
  );
}

function approvalRequests(data: Overview) {
  return data.approvals.flatMap((approval) => {
    const action = data.actions.find(
      (item) => item.id === approval.action_id && item.revision === approval.action_revision,
    );
    if (!action) return [];
    const expired = Date.parse(approval.expires_at) <= data.checkedAt;
    const actionable =
      !expired &&
      approval.status === "pending" &&
      data.record.status === "awaiting_approval" &&
      action.status === "awaiting_approval";
    return [{ action, approval, actionable, expired }];
  });
}

const consequencesByEffect = {
  irreversible: "Una vez ejecutada, ExpedIA no podrá deshacer esta acción.",
  reversible: "La acción es reversible. El permiso solo cubre lo que figura en esta revisión.",
  read_only: "La acción es de consulta. El permiso solo permite consultar los datos de esta revisión.",
};

function CurrentApproval({
  data,
  request,
}: Readonly<{
  data: Overview;
  request: ReturnType<typeof approvalRequests>[number];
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
      fields={
        review
          ? Object.entries(review.fields).map(([label, value]) => ({
              label,
              value:
                value === null || value === ""
                  ? "Vacío"
                  : typeof value === "boolean"
                    ? value
                      ? "Sí"
                      : "No"
                    : String(value),
            }))
          : undefined
      }
      attachments={
        review ? (
          review.attachments.length ? (
            <ul className="divide-y divide-divider">
              {review.attachments.map(({ kind, file }) => (
                <li key={`${kind}-${file.id}`}>
                  <a
                    className="button button-quiet max-w-full justify-start px-1 text-left text-primary"
                    href={`/api/expedientes/${data.record.id}/archivos/${kind}/${file.id}`}
                  >
                    <FileText size={16} className="shrink-0" aria-hidden="true" />
                    <span className="min-w-0 wrap-anywhere">Descargar {file.file_name}</span>
                  </a>
                </li>
              ))}
            </ul>
          ) : (
            <p className="text-sm text-muted">Esta acción no tiene archivos adjuntos.</p>
          )
        ) : undefined
      }
    >
      {!review && (
        <p className="mb-4 rounded-xl border border-warning/25 bg-warning-soft p-3 text-sm text-warning">
          Faltan datos o archivos para revisar la acción completa. Podrás autorizarla cuando estén disponibles.
        </p>
      )}
      <ApprovalPreview
        key={approval.id}
        reviewAvailable={!!review}
        binding={{
          caseId: data.record.id,
          actionId: action.id,
          revision: action.revision,
          approvalId: approval.id,
        }}
      />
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
        <h1 id="estado-autorizacion" tabIndex={-1}>
          Autorizaciones
        </h1>
        <p className="text-muted">Aquí puedes revisar qué se propone hacer y consultar las decisiones registradas.</p>
      </header>
      {!requests.length && <p className="text-muted">Este trámite todavía no tiene solicitudes de autorización.</p>}
      {current && <CurrentApproval data={data} request={current} />}
      {others.length > 0 && (
        <section className="space-y-3" aria-label="Historial de autorizaciones">
          <h2>{current ? "Otras solicitudes" : "Solicitudes registradas"}</h2>
          {others.map(({ action, approval, expired }) => (
            <Disclosure
              key={approval.id}
              title={`${approval.status === "approved" ? "Autorizada" : approval.status === "rejected" ? "Rechazada" : expired ? "Vencida" : "Pendiente"} · ${action.target}`}
            >
              <p className="wrap-anywhere text-sm text-muted">{action.description}</p>
              {approval.decided_at && (
                <p className="mt-2 font-mono text-xs tabular-nums text-muted">
                  {dateFormat.format(new Date(approval.decided_at))}
                </p>
              )}
              {approval.status === "approved" && action.status === "awaiting_approval" && (
                <p className="mt-2 text-sm text-muted">Decisión guardada. La acción sigue pendiente de ejecución.</p>
              )}
            </Disclosure>
          ))}
        </section>
      )}
    </>
  );
}

export async function LiveCase({
  view,
  searchParams,
}: Readonly<{
  view: "execution" | "documents" | "approval" | "result";
  searchParams: Search;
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
    return (
      <div className="page-frame space-y-6">
        {engineBaseUrlFromEnv() && <CaseEventStream caseId={id} />}
        <Execution data={data} partialUpload={params.adjuntos === "pendientes"} />
      </div>
    );
  }

  return (
    <div className="page-frame max-w-3xl space-y-6">
      <Link href={caseLink("/ejecucion", id)} className="button button-quiet min-h-10 px-2 text-primary">
        <ArrowLeft size={16} aria-hidden="true" /> Volver al expediente
      </Link>
      {view === "documents" && (
        <>
          <header className="space-y-2">
            <StatusBadge tone={caseStatusLabels[data.record.status].tone}>
              {caseStatusLabels[data.record.status].label}
            </StatusBadge>
            <h1>Documentos del trámite</h1>
            <p className="text-muted">
              Añade los archivos que ya tienes. Desde aquí también puedes descargar los documentos guardados.
            </p>
          </header>
          <CaseDocumentForm caseId={id} />
          <CaseInformation
            caseId={id}
            requests={data.informationRequests}
            files={data.documents}
            canRespond={data.record.status === "awaiting_input"}
            allowUpload={false}
          />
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
    <div className="result-reveal space-y-6">
      <header className="space-y-3 rounded-2xl border border-divider bg-panel p-5 sm:p-6">
        <StatusBadge tone={completion ? "green" : receipts.length ? "cyan" : "neutral"}>
          {completion ? "Cierre verificado" : receipts.length ? "Comprobante disponible" : "Resultado pendiente"}
        </StatusBadge>
        <p className="wrap-anywhere text-sm font-medium text-muted">{caseTitle(record.request)}</p>
        <h1>{completion ? "Trámite completado" : receipts.length ? "Comprobante disponible" : "Resultado pendiente"}</h1>
        <p className="wrap-anywhere whitespace-pre-wrap text-muted">
          {completion
            ? completion.verification_note ?? "Consultamos la evidencia que respalda el cierre del expediente."
            : receipts.length
              ? "Puedes descargar el comprobante registrado. El estado del trámite y cualquier decisión oficial se consultan por separado."
              : "Todavía no hay un resultado final confirmado para este expediente."}
        </p>
      </header>

      {receipts.length > 0 && (
        <Panel className="space-y-3">
          <h2 id="comprobantes">Comprobantes de recepción</h2>
          {receipts.map(({ file, source, verifiedAt }, index) => (
            <div key={file.id} className="border-t border-divider pt-3 first:border-t-0 first:pt-0">
              <CaseFiles files={[file]} caseId={record.id} kind="artifacts" primaryId={index === 0 ? file.id : undefined} />
              <Disclosure title={`Evidencia de ${file.file_name}`}>
                <DetailList
                  items={[
                    { label: "Fuente", value: source.title },
                    { label: "Emisor", value: source.publisher },
                    { label: "Fecha de verificación", value: dateFormat.format(new Date(verifiedAt)) },
                  ]}
                />
              </Disclosure>
            </div>
          ))}
        </Panel>
      )}

      {completion && record.completedAt && (
        <Panel>
          <Disclosure title="Cómo se verificó el cierre" defaultOpen>
            <DetailList
              items={[
                { label: "Fuente", value: completion.title },
                { label: "Emisor", value: completion.publisher },
                { label: "Fecha de cierre", value: dateFormat.format(new Date(record.completedAt)) },
              ]}
            />
          </Disclosure>
        </Panel>
      )}

      {otherFiles.length > 0 && (
        <Panel>
          <Disclosure title={`Otros archivos disponibles (${otherFiles.length})`}>
            <CaseFiles files={otherFiles} caseId={record.id} kind="artifacts" />
          </Disclosure>
        </Panel>
      )}

      {!completion && (
        <p className="text-sm text-muted">Estado del trámite: {caseStatusLabels[record.status].label}.</p>
      )}
    </div>
  );
}
