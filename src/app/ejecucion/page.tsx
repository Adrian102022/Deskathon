import type { Metadata } from "next";
import Link from "next/link";
import { ArrowRight } from "lucide-react";
import { LiveCase, type CaseSearchParams } from "@/components/live-case";
import { Disclosure, Panel, StatusBadge } from "@/components/procedure-ui";
import { ProcedureTimeline } from "@/components/procedure-timeline";
import { supabaseConfig } from "@/lib/supabase/config";

export const metadata: Metadata = { title: "Seguimiento del trámite | ExpedIA" };

const milestones = [
  { id: "requirements", title: "Revisión de requisitos", status: { label: "Paso de ejemplo", tone: "neutral" } },
  { id: "documents", title: "Revisión de documentos", status: { label: "Paso de ejemplo", tone: "neutral" } },
  { id: "information", title: "Completar información", status: { label: "Te toca", tone: "amber" } },
  { id: "submit", title: "Revisión y autorización", status: { label: "Después", tone: "neutral" } },
] as const;

export default function ExecutionPage({ searchParams }: Readonly<{ searchParams: CaseSearchParams }>) {
  if (supabaseConfig()) return <LiveCase view="execution" searchParams={searchParams} />;

  return (
    <div className="page-frame space-y-7 sm:space-y-9">
      <header className="space-y-3">
        <StatusBadge tone="amber">Faltan datos · Ejemplo</StatusBadge>
        <h1>Solicitud de beca de posgrado</h1>
        <p className="text-muted">Recorrido de ejemplo. Ningún documento se ha revisado ni enviado.</p>
      </header>
      <Panel className="space-y-3 border-l-2 border-l-warning">
        <h2>Tu siguiente paso</h2>
        <p className="text-muted">En este ejemplo se pide la cuenta de depósito y una carta firmada por tu coordinación académica.</p>
        <Link href="/datos-faltantes" className="button button-primary w-full sm:w-auto">
          Ver qué datos faltan <ArrowRight size={16} aria-hidden="true" />
        </Link>
      </Panel>
      <section className="space-y-4" aria-labelledby="avance-ejemplo">
        <h2 id="avance-ejemplo">Avance del trámite</h2>
        <ProcedureTimeline entries={milestones} />
      </section>
      <Disclosure title="Qué se revisaría">
        <p className="text-muted">En un trámite real se consultarían la convocatoria y sus requisitos, y se cotejarían la constancia académica y el documento de identidad.</p>
      </Disclosure>
    </div>
  );
}
