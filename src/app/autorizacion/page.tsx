import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft, FileText } from "lucide-react";
import { ApprovalDocument } from "@/components/approval-document";
import { ApprovalPreview } from "@/components/approval-preview";
import { LiveCase, type CaseSearchParams } from "@/components/live-case";
import { supabaseConfig } from "@/lib/supabase/config";

export const metadata: Metadata = { title: "Autorización previa | ExpedIA" };

const attachments = ["Constancia de estudios", "Documento de identidad", "Carta de postulación"];

export default function ApprovalPage({ searchParams }: Readonly<{ searchParams: CaseSearchParams }>) {
  if (supabaseConfig()) return <LiveCase view="approval" searchParams={searchParams} />;

  return (
    <div className="page-frame max-w-3xl space-y-6">
      <Link href="/ejecucion" className="button button-quiet min-h-10 px-2 text-primary">
        <ArrowLeft size={16} aria-hidden="true" />
        <span>Volver al trámite</span>
      </Link>
      <h1>Revisa antes de autorizar</h1>
      <ApprovalDocument
        status="Ejemplo sin envío"
        action="Enviar la solicitud de beca con el formulario, sus anexos y la declaración de veracidad."
        recipient="Coordinación de becas y posgrado"
        fields={[
          { label: "Solicitante", value: "Persona de ejemplo" },
          { label: "Programa", value: "Maestría en Ciencia de Datos" },
          { label: "Cuenta CLABE", value: "Dato de demostración, sin cuenta real" },
        ]}
        attachments={
          <ul className="divide-y divide-divider text-sm text-muted">
            {attachments.map((attachment) => (
              <li key={attachment} className="flex items-center gap-2.5 py-2.5">
                <FileText size={16} className="shrink-0 text-primary" aria-hidden="true" />
                <span className="text-ink">{attachment}</span>
              </li>
            ))}
          </ul>
        }
        consequences="En un trámite real, el destinatario recibiría los datos y los archivos indicados al ejecutarse el envío. En este ejemplo, confirmar solo abre la vista del resultado."
      >
        <ApprovalPreview />
      </ApprovalDocument>
    </div>
  );
}
