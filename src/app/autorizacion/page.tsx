import type { Metadata } from "next";
import { LiveCase, type CaseSearchParams } from "@/components/live-case";
import { supabaseConfig } from "@/lib/supabase/config";
import Link from "next/link";
import { ClipboardCheck, FileText, Info, Landmark, Send } from "lucide-react";
import { ApprovalPreview } from "@/components/approval-preview";
import { DetailList, Panel, StatusBadge } from "@/components/procedure-ui";

export const metadata: Metadata = { title: "Autorización previa | ExpedIA" };

const attachments = ["Constancia de estudios", "Documento de identidad", "Carta de postulación"];

export default function ApprovalPage({ searchParams }: Readonly<{ searchParams: CaseSearchParams }>) {
  if (supabaseConfig()) return <LiveCase view="approval" searchParams={searchParams} />;
  return (
    <div className="page-frame space-y-5">
      <p className="flex items-start gap-2.5 rounded-lg border border-warning/20 bg-warning-soft px-4 py-3 text-sm font-medium text-warning">
        <Info size={18} className="mt-0.5 shrink-0" aria-hidden="true" />
        Revisión de ejemplo. Ningún trámite se ha presentado.
      </p>
      <header className="space-y-2">
        <h1>Revisa antes de autorizar</h1>
        <p className="text-muted">Consulta quién recibiría el expediente de beca y qué datos y archivos se incluirían.</p>
      </header>

      <div className="grid gap-4 sm:grid-cols-2">
        <Panel as="article" className="space-y-2">
          <div className="flex items-center gap-2 text-sm font-semibold text-muted">
            <Landmark size={18} className="text-primary" aria-hidden="true" /> Destinatario
          </div>
          <h2>Coordinación de becas y posgrado</h2>
          <p className="text-sm text-muted">Ventanilla digital de la convocatoria del ejemplo.</p>
        </Panel>
        <Panel as="article" className="space-y-2">
          <div className="flex items-center gap-2 text-sm font-semibold text-muted">
            <Send size={18} className="text-primary" aria-hidden="true" /> Acción prevista
          </div>
          <h2>Enviar la solicitud de beca</h2>
          <p className="text-sm text-muted">Se enviaría el formulario de solicitud, junto con sus anexos y la declaración de veracidad.</p>
        </Panel>
      </div>

      <Panel className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-x-4">
          <h2 className="flex items-center gap-2"><ClipboardCheck size={18} className="text-primary" aria-hidden="true" /> Datos del formulario</h2>
          <Link href="/datos-faltantes" className="button button-quiet px-2 text-primary">Revisar datos faltantes</Link>
        </div>
        <DetailList columns={2} items={[
          { label: "Solicitante", value: "Persona de ejemplo" },
          { label: "Programa", value: "Maestría en Ciencia de Datos" },
          { label: "Cuenta CLABE", value: "Dato de demostración, sin cuenta real" },
        ]} />
      </Panel>

      <Panel className="space-y-3">
        <h2>Documentos del expediente</h2>
        <ul className="divide-y divide-divider">
          {attachments.map((attachment) => (
            <li key={attachment} className="flex flex-wrap items-center gap-2 py-2.5 text-sm">
              <FileText size={16} className="shrink-0 text-primary" aria-hidden="true" />
              <span className="flex-1">{attachment}</span>
              <StatusBadge tone="neutral">De ejemplo</StatusBadge>
            </li>
          ))}
        </ul>
      </Panel>

      <ApprovalPreview />
    </div>
  );
}
