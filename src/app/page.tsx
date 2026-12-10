import Link from "next/link";
import { ArrowRight, CheckCircle2, ChevronRight, Clock3, FileCheck2, ShieldCheck } from "lucide-react";
import { redirect } from "next/navigation";
import { AssistantMark } from "@/components/assistant-mark";
import { ProgressBar, StatusBadge } from "@/components/procedure-ui";
import { RequestForm } from "@/components/request-form";
import { listCases } from "@/features/cases/persistence";
import { caseLink, caseProgress, caseStatusLabels, caseTitle } from "@/features/cases/presentation";
import { supabaseConfig } from "@/lib/supabase/config";
import { getSession } from "@/lib/supabase/session";

const dateFormat = new Intl.DateTimeFormat("es-MX", {
  dateStyle: "medium",
  timeZone: "America/Mexico_City",
});

async function PersistedHome() {
  const session = await getSession();
  if (!session) redirect("/acceso");
  const records = await listCases(session);

  const attentionRecords = records.filter(
    (item) => item.status === "awaiting_approval" || item.status === "awaiting_input",
  );
  const urgentCase = attentionRecords[0];
  const completedCount = records.filter((item) => item.status === "completed").length;

  return (
    <div className="mx-auto grid w-full max-w-[76rem] gap-6 px-4 py-6 sm:px-6 lg:grid-cols-[minmax(0,1fr)_272px] lg:py-8 xl:grid-cols-[minmax(0,1fr)_312px] xl:gap-8">
      <div className="min-w-0 space-y-8">
        <section id="solicitar" aria-labelledby="titulo-inicio" className="scroll-mt-20 space-y-4">
          <header className="space-y-2">
            <h1 id="titulo-inicio">¿Qué trámite necesitas realizar hoy?</h1>
            <p className="max-w-prose text-sm leading-relaxed text-muted sm:text-base">
              Cuéntamelo con tus propias palabras. Preparo tu expediente y te pido autorización antes de realizar cualquier envío.
            </p>
          </header>
          <RequestForm demo={false} />
        </section>

        <section
          aria-labelledby="conversacion-asistente"
          className="rounded-2xl border border-divider bg-panel p-4 sm:p-5"
        >
          <div className="flex items-start gap-3">
            <AssistantMark size={34} active={attentionRecords.length === 0} />
            <div className="min-w-0 flex-1 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 id="conversacion-asistente" className="text-sm font-semibold text-ink">
                  Asistente ExpedIA
                </h2>
                <StatusBadge tone={urgentCase ? "amber" : "cyan"} pulse={!urgentCase}>
                  {urgentCase ? "Requiere tu atención" : "Disponible"}
                </StatusBadge>
              </div>
              {urgentCase ? (
                <div className="space-y-3">
                  <p className="text-sm leading-relaxed text-muted">
                    Tienes un trámite esperando tu confirmación o datos:{" "}
                    <span className="font-medium text-ink">«{caseTitle(urgentCase.request)}»</span>.
                  </p>
                  <Link href={caseLink("/ejecucion", urgentCase.id)} className="button button-secondary min-h-10 text-xs sm:text-sm">
                    <span>Revisar trámite pendiente</span>
                    <ArrowRight size={15} aria-hidden="true" />
                  </Link>
                </div>
              ) : records.length > 0 ? (
                <p className="text-sm leading-relaxed text-muted">
                  Tienes {records.length} {records.length === 1 ? "trámite guardado" : "trámites guardados"}. Abre cualquiera abajo para ver su progreso o escribe una nueva solicitud arriba.
                </p>
              ) : (
                <p className="text-sm leading-relaxed text-muted">
                  Aún no tienes trámites registrados. Escribe arriba qué necesitas y crearé tu primer expediente privado.
                </p>
              )}
            </div>
          </div>
        </section>

        <section id="mis-tramites" tabIndex={-1} className="scroll-mt-20 space-y-4" aria-labelledby="tramites-guardados">
          <div className="flex items-center justify-between gap-3">
            <h2 id="tramites-guardados">Trámites y resultados</h2>
            {records.length > 0 && (
              <span className="font-mono text-xs tabular-nums text-muted">
                {records.length} {records.length === 1 ? "expediente" : "expedientes"}
              </span>
            )}
          </div>

          {records.length > 0 ? (
            <ul className="space-y-3">
              {records.map((record) => {
                const status = caseStatusLabels[record.status];
                const progress = caseProgress(record.status);
                return (
                  <li key={record.id}>
                    <Link
                      href={caseLink("/ejecucion", record.id)}
                      className="case-row group block rounded-2xl border border-divider bg-panel p-4 hover:border-outline hover:bg-tint/70 sm:p-5"
                    >
                      <div className="flex items-start justify-between gap-3">
                        <div className="min-w-0 flex-1 space-y-2">
                          <div className="flex flex-wrap items-center gap-2">
                            <StatusBadge tone={status.tone} pulse={progress.active}>
                              {status.label}
                            </StatusBadge>
                            <span className="font-mono text-xs tabular-nums text-muted">
                              {dateFormat.format(new Date(record.updatedAt))}
                            </span>
                          </div>
                          <h3 className="line-clamp-2 wrap-anywhere text-base font-semibold text-ink">
                            {caseTitle(record.request)}
                          </h3>
                        </div>
                        <ChevronRight
                          size={18}
                          className="mt-1 shrink-0 text-muted transition-transform group-hover:translate-x-0.5 group-hover:text-primary"
                          aria-hidden="true"
                        />
                      </div>
                      <div className="mt-4">
                        <ProgressBar
                          percent={progress.percent}
                          label={`Etapa ${progress.step} de ${progress.total}`}
                        />
                      </div>
                    </Link>
                  </li>
                );
              })}
            </ul>
          ) : (
            <div className="rounded-2xl border border-dashed border-divider bg-panel/60 p-6 text-center">
              <p className="text-sm text-muted">Aquí aparecerán tus solicitudes guardadas y sus comprobantes.</p>
            </div>
          )}
        </section>
      </div>

      <aside aria-label="Resumen contextual" className="space-y-4">
        <section className="rounded-2xl border border-divider bg-panel p-4 sm:p-5" aria-labelledby="estado-general">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 id="estado-general" className="text-sm font-semibold">Estado del asistente</h2>
            <StatusBadge tone="green" pulse>Activo</StatusBadge>
          </div>
          <p className="mt-2 text-xs leading-relaxed text-muted">
            Tu asistente organiza cada gestión paso a paso y te avisa cuando necesita un dato o tu autorización.
          </p>
          <ol className="mt-4 space-y-2.5 border-t border-divider pt-3 text-xs text-muted">
            <li className="flex items-center gap-2.5">
              <Clock3 size={14} className="shrink-0 text-primary" aria-hidden="true" />
              <span>Revisa requisitos y documentos</span>
            </li>
            <li className="flex items-center gap-2.5">
              <ShieldCheck size={14} className="shrink-0 text-cyan" aria-hidden="true" />
              <span>Pide permiso antes de enviar</span>
            </li>
            <li className="flex items-center gap-2.5">
              <FileCheck2 size={14} className="shrink-0 text-success" aria-hidden="true" />
              <span>Guarda tus comprobantes</span>
            </li>
          </ol>
        </section>

        <section className="rounded-2xl border border-divider bg-panel p-4 sm:p-5" aria-labelledby="pendientes-panel">
          <h2 id="pendientes-panel" className="text-sm font-semibold">Actividad reciente</h2>
          {attentionRecords.length > 0 ? (
            <ul className="mt-3 space-y-2">
              {attentionRecords.slice(0, 3).map((item) => (
                <li key={item.id}>
                  <Link
                    href={caseLink("/ejecucion", item.id)}
                    className="block rounded-xl border border-warning/25 bg-warning-soft/50 p-3 text-xs hover:bg-warning-soft"
                  >
                    <p className="font-semibold text-warning">{caseStatusLabels[item.status].label}</p>
                    <p className="mt-1 line-clamp-2 wrap-anywhere text-ink">{caseTitle(item.request)}</p>
                  </Link>
                </li>
              ))}
            </ul>
          ) : completedCount > 0 ? (
            <p className="mt-2 flex items-center gap-2 text-xs text-success">
              <CheckCircle2 size={15} className="shrink-0" aria-hidden="true" />
              <span>{completedCount} {completedCount === 1 ? "trámite completado" : "trámites completados"}.</span>
            </p>
          ) : (
            <p className="mt-2 text-xs leading-relaxed text-muted">
              No hay acciones pendientes por ahora.
            </p>
          )}
        </section>
      </aside>
    </div>
  );
}

export default function HomePage() {
  if (supabaseConfig()) return <PersistedHome />;

  return (
    <div className="mx-auto grid w-full max-w-[76rem] gap-6 px-4 py-6 sm:px-6 lg:grid-cols-[minmax(0,1fr)_272px] lg:py-8 xl:grid-cols-[minmax(0,1fr)_312px] xl:gap-8">
      <div className="min-w-0 space-y-8">
        <section id="solicitar" className="scroll-mt-20 space-y-4" aria-labelledby="titulo-inicio">
          <header className="space-y-2">
            <h1 id="titulo-inicio">¿Qué trámite necesitas realizar hoy?</h1>
            <p className="max-w-prose text-sm leading-relaxed text-muted sm:text-base">
              Estás en la vista previa. Prueba redactar una solicitud o abre el ejemplo guiado de beca para ver cómo te acompaño paso a paso.
            </p>
          </header>
          <RequestForm demo />
        </section>

        <section
          aria-labelledby="conversacion-ejemplo"
          className="rounded-2xl border border-divider bg-panel p-4 sm:p-5"
        >
          <div className="flex items-start gap-3">
            <AssistantMark size={34} active />
            <div className="min-w-0 flex-1 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 id="conversacion-ejemplo" className="text-sm font-semibold text-ink">
                  Asistente ExpedIA
                </h2>
                <StatusBadge tone="cyan" pulse>Ejemplo disponible</StatusBadge>
              </div>
              <p className="text-sm leading-relaxed text-muted">
                Tengo un trámite de ejemplo preparado: <span className="font-medium text-ink">Solicitud de beca de posgrado</span>. Ya revisé los requisitos iniciales y solo faltan dos datos para continuar.
              </p>
              <div className="flex flex-wrap gap-2">
                <Link href="/ejecucion" className="button button-primary min-h-10 text-xs sm:text-sm">
                  <span>Ver trámite de ejemplo</span>
                  <ArrowRight size={15} aria-hidden="true" />
                </Link>
                <Link href="/datos-faltantes" className="button button-secondary min-h-10 text-xs sm:text-sm">
                  <span>Ver datos pendientes</span>
                </Link>
              </div>
            </div>
          </div>
        </section>

        <section id="mis-tramites" tabIndex={-1} className="scroll-mt-20 space-y-4" aria-labelledby="tramites-guardados">
          <div className="flex items-center justify-between gap-3">
            <h2 id="tramites-guardados">Trámite en vista previa</h2>
            <span className="text-xs text-muted">Sin guardado en cuenta</span>
          </div>
          <Link
            href="/ejecucion"
            className="case-row group block rounded-2xl border border-divider bg-panel p-4 hover:border-outline hover:bg-tint/70 sm:p-5"
          >
            <div className="flex items-start justify-between gap-3">
              <div className="min-w-0 flex-1 space-y-2">
                <StatusBadge tone="amber">Requiere datos · Ejemplo</StatusBadge>
                <h3 className="text-base font-semibold text-ink">Solicitud de beca de posgrado</h3>
                <p className="text-xs text-muted">Falta la cuenta de depósito y la carta de postulación.</p>
              </div>
              <ChevronRight
                size={18}
                className="mt-1 shrink-0 text-muted transition-transform group-hover:translate-x-0.5 group-hover:text-primary"
                aria-hidden="true"
              />
            </div>
            <div className="mt-4">
              <ProgressBar percent={55} label="Paso 3 de 4 · Completar información" />
            </div>
          </Link>
        </section>
      </div>

      <aside aria-label="Resumen contextual" className="space-y-4">
        <section className="rounded-2xl border border-divider bg-panel p-4 sm:p-5" aria-labelledby="estado-general-demo">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h2 id="estado-general-demo" className="text-sm font-semibold">Estado del asistente</h2>
            <StatusBadge tone="blue" pulse>Vista previa</StatusBadge>
          </div>
          <p className="mt-2 text-xs leading-relaxed text-muted">
            Así funciona ExpedIA cuando delegas un trámite real:
          </p>
          <ol className="mt-4 space-y-2.5 border-t border-divider pt-3 text-xs text-muted">
            <li className="flex items-center gap-2.5">
              <Clock3 size={14} className="shrink-0 text-primary" aria-hidden="true" />
              <span>Identifica requisitos y documentos</span>
            </li>
            <li className="flex items-center gap-2.5">
              <ShieldCheck size={14} className="shrink-0 text-cyan" aria-hidden="true" />
              <span>Solicita autorización explícita</span>
            </li>
            <li className="flex items-center gap-2.5">
              <FileCheck2 size={14} className="shrink-0 text-success" aria-hidden="true" />
              <span>Entrega el comprobante verificado</span>
            </li>
          </ol>
        </section>

        <section className="rounded-2xl border border-divider bg-panel p-4 sm:p-5" aria-labelledby="siguiente-demo">
          <h2 id="siguiente-demo" className="text-sm font-semibold">Siguiente paso del ejemplo</h2>
          <Link
            href="/datos-faltantes"
            className="mt-3 block rounded-xl border border-warning/25 bg-warning-soft/50 p-3 text-xs hover:bg-warning-soft"
          >
            <p className="font-semibold text-warning">2 datos pendientes</p>
            <p className="mt-1 text-ink">Revisar cuenta CLABE y carta de postulación.</p>
          </Link>
        </section>
      </aside>
    </div>
  );
}
