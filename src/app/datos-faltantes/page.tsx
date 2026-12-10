import type { Metadata } from "next";
import { LiveCase, type CaseSearchParams } from "@/components/live-case";
import { supabaseConfig } from "@/lib/supabase/config";
import Link from "next/link";
import { ArrowLeft } from "lucide-react";
import { MissingInfoForm } from "@/components/missing-info-form";
import { StatusBadge } from "@/components/procedure-ui";

export const metadata: Metadata = { title: "Información y documentos | ExpedIA" };

export default function MissingInformationPage({ searchParams }: Readonly<{ searchParams: CaseSearchParams }>) {
  if (supabaseConfig()) return <LiveCase view="documents" searchParams={searchParams} />;
  return (
    <div className="page-frame max-w-2xl space-y-5">
      <Link href="/ejecucion" className="inline-flex min-h-11 items-center gap-2 rounded-lg text-sm font-semibold text-primary hover:underline">
        <ArrowLeft size={16} aria-hidden="true" /> Volver al expediente
      </Link>
      <header className="space-y-2">
        <StatusBadge tone="amber">2 datos pendientes · Ejemplo</StatusBadge>
        <h1>Completa los datos de la beca</h1>
        <p className="text-muted">La institución usaría la cuenta para depositar la beca y la carta firmada para confirmar que tu coordinación te postuló. Usa datos ficticios o deja los campos vacíos para continuar con el ejemplo.</p>
      </header>
      <MissingInfoForm />
    </div>
  );
}
