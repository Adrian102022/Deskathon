import type { Metadata } from "next";
import Link from "next/link";
import { ArrowLeft } from "lucide-react";
import { LiveCase, type CaseSearchParams } from "@/components/live-case";
import { MissingInfoForm } from "@/components/missing-info-form";
import { StatusBadge } from "@/components/procedure-ui";
import { supabaseConfig } from "@/lib/supabase/config";

export const metadata: Metadata = { title: "Información y documentos | ExpedIA" };

export default function MissingInformationPage({ searchParams }: Readonly<{ searchParams: CaseSearchParams }>) {
  if (supabaseConfig()) return <LiveCase view="documents" searchParams={searchParams} />;

  return (
    <div className="page-frame max-w-2xl space-y-6">
      <Link href="/ejecucion" className="button button-quiet min-h-10 px-2 text-primary">
        <ArrowLeft size={16} aria-hidden="true" />
        <span>Volver al expediente</span>
      </Link>
      <header className="space-y-3">
        <StatusBadge tone="amber">2 datos pendientes · Ejemplo</StatusBadge>
        <h1>Completa los datos de la beca</h1>
        <p className="text-muted">
          La institución usaría la cuenta para depositar la beca y la carta firmada para confirmar que tu coordinación te postuló. Usa datos ficticios o deja los campos vacíos para continuar con el ejemplo.
        </p>
      </header>
      <MissingInfoForm />
    </div>
  );
}
