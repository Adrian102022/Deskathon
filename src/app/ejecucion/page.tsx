import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft, FileCheck2, FolderOpen } from "lucide-react";
import { ExecutionMonitor } from "@/components/execution-monitor";
import { LiveCase, type CaseSearchParams } from "@/components/live-case";
import { Disclosure, Panel } from "@/components/procedure-ui";
import { ProcedureTimeline } from "@/components/procedure-timeline";
import { supabaseConfig } from "@/lib/supabase/config";

export const metadata: Metadata = { title: "Seguimiento del trámite | ExpedIA" };

const milestones = [
  { id: "requirements", title: "Revisión de requisitos de la convocatoria", status: { label: "Completado", tone: "green" } },
  { id: "documents", title: "Validación de documentos académicos", status: { label: "Completado", tone: "green" } },
  { id: "information", title: "Completar información bancaria y carta", status: { label: "Te toca", tone: "amber" } },
  { id: "submit", title: "Revisión final y autorización previa", status: { label: "Pendiente", tone: "neutral" } },
] as const;

export default function ExecutionPage({ searchParams }: Readonly<{ searchParams: CaseSearchParams }>) {
  if (supabaseConfig()) return <LiveCase view="execution" searchParams={searchParams} />;

  return (
    <div className="page-frame space-y-6">
      <div className="flex items-center justify-between gap-2">
        <Link href="/" className="button button-quiet min-h-10 px-2 text-primary">
          <ArrowLeft size={16} aria-hidden="true" />
          <span>Inicio</span>
        </Link>
        <span className="font-mono text-xs tabular-nums text-muted">Ejemplo guiado · Paso 3 de 4</span>
      </div>

      <ExecutionMonitor
        title="Solicitud de beca de posgrado"
        objective="Faltan la cuenta de depósito y una carta firmada por tu coordinación académica para dejar lista la solicitud antes de autorizar el envío."
        statusLabel="Requiere datos · Ejemplo"
        statusTone="amber"
        percent={55}
        stepLabel="Progreso del ejemplo · 2 de 4 etapas completadas"
        active={false}
        canPause
        nextAction={{ href: "/datos-faltantes", label: "Ver qué datos faltan" }}
      />

      <div className="grid gap-6 lg:grid-cols-2">
        <Panel className="space-y-4">
          <div className="flex items-center justify-between gap-2">
            <h2>Actividades del asistente</h2>
            <span className="text-xs text-muted">4 etapas</span>
          </div>
          <ProcedureTimeline entries={milestones} />
        </Panel>

        <Panel className="space-y-4">
          <h2>Historial de acciones</h2>
          <ul className="divide-y divide-divider text-sm">
            <li className="flex items-baseline justify-between gap-3 py-2.5 first:pt-0">
              <span className="text-ink">Se organizó la vista previa de solicitud de beca.</span>
              <span className="shrink-0 font-mono text-xs text-muted">Ejemplo</span>
            </li>
            <li className="flex items-baseline justify-between gap-3 py-2.5 last:pb-0">
              <span className="text-muted">En un trámite real, aquí aparecerá cada avance con su hora exacta y sin registros técnicos.</span>
            </li>
          </ul>
        </Panel>
      </div>

      <section aria-labelledby="resultados-ejemplo" className="space-y-4">
        <h2 id="resultados-ejemplo">Resultados y documentos</h2>
        <div className="grid gap-4 sm:grid-cols-2">
          <Panel className="space-y-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-ink">
              <FolderOpen size={17} className="text-primary" aria-hidden="true" />
              <span>Documentos del ejemplo</span>
            </div>
            <p className="text-sm text-muted">
              La carta firmada y los documentos académicos formarían parte del expediente. Esta vista previa no guarda archivos.
            </p>
            <Link href="/datos-faltantes" className="button button-secondary w-full sm:w-auto">
              Ir a datos y archivos
            </Link>
          </Panel>

          <Panel className="space-y-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-ink">
              <FileCheck2 size={17} className="text-cyan" aria-hidden="true" />
              <span>Resultado y comprobantes</span>
            </div>
            <p className="text-sm text-muted">
              Podrás revisar qué se envía antes de confirmar y consultar el comprobante final al terminar.
            </p>
            <Link href="/autorizacion" className="button button-secondary w-full sm:w-auto">
              Ver vista de autorización
            </Link>
          </Panel>
        </div>
      </section>

      <Panel>
        <Disclosure title="Qué se revisaría en un trámite real">
          <p className="text-sm text-muted">
            En un expediente guardado se consultarían la convocatoria y sus requisitos oficiales, y se cotejarían tu constancia académica y documento de identidad antes de pedir tu autorización.
          </p>
        </Disclosure>
      </Panel>
    </div>
  );
}
