import type { Metadata } from "next";
import Link from "next/link";
import { ArrowRight } from "lucide-react";
import { LiveCase, type CaseSearchParams } from "@/components/live-case";
import { DetailList, Disclosure, Panel, StatusBadge } from "@/components/procedure-ui";
import { supabaseConfig } from "@/lib/supabase/config";

export const metadata: Metadata = { title: "Resultado del trámite | ExpedIA" };

export default function CompletedPage({ searchParams }: Readonly<{ searchParams: CaseSearchParams }>) {
  if (supabaseConfig()) return <LiveCase view="result" searchParams={searchParams} />;

  return (
    <div className="page-frame max-w-3xl space-y-6">
      <header className="result-reveal space-y-3 rounded-2xl border border-divider bg-panel p-5 sm:p-6">
        <StatusBadge tone="neutral">Ejemplo · Solicitud de beca</StatusBadge>
        <h1>Resultado pendiente</h1>
        <p className="text-muted">
          En este ejemplo no se presentó una solicitud. En un trámite real, aquí aparecería el resultado verificado cuando exista evidencia.
        </p>
      </header>
      <Panel className="space-y-4">
        <h2 id="comprobante-ejemplo">Comprobante de recepción</h2>
        <DetailList
          columns={2}
          items={[
            { label: "Folio oficial", value: "Sin folio" },
            { label: "Comprobante para descargar", value: "Sin archivo en esta vista" },
          ]}
        />
      </Panel>
      <Panel>
        <Disclosure title="Qué pasa después de la recepción" defaultOpen>
          <p className="text-sm text-muted">
            En un trámite real, el folio permite consultar la solicitud con la institución. La recepción y la decisión sobre la beca son etapas distintas.
          </p>
        </Disclosure>
      </Panel>
      <Link href="/" className="button button-primary w-full sm:w-auto">
        <span>Volver al inicio</span>
        <ArrowRight size={16} aria-hidden="true" />
      </Link>
    </div>
  );
}
