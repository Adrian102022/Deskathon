import type { Metadata } from "next";
import { LiveCase, type CaseSearchParams } from "@/components/live-case";
import { supabaseConfig } from "@/lib/supabase/config";
import Link from "next/link";
import { ArrowRight } from "lucide-react";
import { Disclosure, DetailList } from "@/components/procedure-ui";

export const metadata: Metadata = { title: "Resultado del trámite | ExpedIA" };

export default function CompletedPage({ searchParams }: Readonly<{ searchParams: CaseSearchParams }>) {
  if (supabaseConfig()) return <LiveCase view="result" searchParams={searchParams} />;
  return (
    <div className="page-frame space-y-6">
      <header className="space-y-3 border-b border-divider pb-5">
        <p className="text-sm font-semibold text-muted">Ejemplo · Solicitud de beca</p>
        <h1>Resultado pendiente</h1>
        <p className="text-muted">En este ejemplo no se presentó una solicitud. En un trámite real, aquí aparecería el resultado cuando exista evidencia.</p>
      </header>
      <section aria-labelledby="comprobante-ejemplo" className="space-y-4">
        <h2 id="comprobante-ejemplo">Comprobante de recepción</h2>
        <DetailList columns={2} items={[
          { label: "Folio oficial", value: "Sin folio" },
          { label: "Comprobante para descargar", value: "Sin archivo en esta vista" },
        ]} />
      </section>
      <Disclosure title="Qué pasa después de la recepción">
        <p className="text-muted">En un trámite real, el folio permite consultar la solicitud con la institución. La recepción y la decisión sobre la beca son etapas distintas.</p>
      </Disclosure>
      <Link href="/" className="button button-primary w-full sm:w-auto">Volver al inicio <ArrowRight size={16} aria-hidden="true" /></Link>
    </div>
  );
}
