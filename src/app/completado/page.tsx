import type { Metadata } from "next";
import { LiveCase, type CaseSearchParams } from "@/components/live-case";
import { supabaseConfig } from "@/lib/supabase/config";
import Link from "next/link";
import { ArrowRight, FileText } from "lucide-react";
import { Disclosure, DetailList, Panel, StatusBadge } from "@/components/procedure-ui";

export const metadata: Metadata = { title: "Resultado del trámite | ExpedIA" };

export default function CompletedPage({ searchParams }: Readonly<{ searchParams: CaseSearchParams }>) {
  if (supabaseConfig()) return <LiveCase view="result" searchParams={searchParams} />;
  return (
    <div className="page-frame space-y-6">
      <header className="space-y-3">
        <StatusBadge tone="neutral">Ejemplo sin envío</StatusBadge>
        <h1>Así verías el resultado de tu trámite</h1>
        <p className="text-muted">Si la institución confirma la recepción de una solicitud de beca, aquí encontrarás el folio y su comprobante.</p>
      </header>
      <Panel className="space-y-4">
        <h2 className="flex items-center gap-2"><FileText size={19} className="text-primary" aria-hidden="true" /> Comprobante de recepción</h2>
        <DetailList columns={2} items={[
          { label: "Folio oficial", value: "Sin folio" },
          { label: "Comprobante para descargar", value: "Sin archivo en esta vista" },
        ]} />
      </Panel>
      <Disclosure title="Qué pasa después de la recepción">
        <p className="text-muted">En un trámite real, el folio permite consultar la solicitud con la institución. La recepción y la decisión sobre la beca son etapas distintas.</p>
      </Disclosure>
      <Link href="/" className="button button-primary w-full sm:w-auto">Volver al inicio <ArrowRight size={16} aria-hidden="true" /></Link>
    </div>
  );
}
