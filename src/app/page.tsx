import Link from "next/link";
import { ArrowRight, ChevronRight } from "lucide-react";
import { redirect } from "next/navigation";
import { signOut } from "@/app/acceso/actions";
import { RequestForm } from "@/components/request-form";
import { Disclosure } from "@/components/procedure-ui";
import { listCases } from "@/features/cases/persistence";
import { caseLink, caseStatusLabels, caseTitle } from "@/features/cases/presentation";
import { supabaseConfig } from "@/lib/supabase/config";
import { getSession } from "@/lib/supabase/session";

async function PersistedHome() {
  const session = await getSession();
  if (!session) redirect("/acceso");
  const records = await listCases(session);

  return (
    <div className="page-frame space-y-12 sm:space-y-16 sm:pt-16">
      <section aria-labelledby="titulo-inicio" className="space-y-6">
        <header className="space-y-3">
          <h1 id="titulo-inicio">¿Qué trámite necesitas?</h1>
          <p className="max-w-prose text-muted">Cuéntanos qué quieres resolver con tus propias palabras. Puedes añadir documentos después.</p>
        </header>
        <RequestForm demo={false} />
      </section>
      <section id="mis-tramites" tabIndex={-1} className="space-y-3 border-t border-divider pt-6" aria-labelledby="tramites-guardados">
        <h2 id="tramites-guardados">Mis trámites</h2>
        {records.length > 0 ? (
          <ul className="divide-y divide-divider">
            {records.map((record) => (
              <li key={record.id}>
                <Link href={caseLink("/ejecucion", record.id)} className="case-row flex min-h-11 items-center gap-3 rounded-lg px-2 py-3 hover:bg-tint">
                  <div className="min-w-0 flex-1">
                    <h3 className="line-clamp-2 wrap-anywhere font-semibold">{caseTitle(record.request)}</h3>
                    <p className="text-sm text-muted">{caseStatusLabels[record.status].label}</p>
                  </div>
                  <ChevronRight size={18} className="shrink-0 text-primary" aria-hidden="true" />
                </Link>
              </li>
            ))}
          </ul>
        ) : <p className="text-muted">Aquí aparecerán tus solicitudes guardadas.</p>}
      </section>
      <form action={signOut} className="border-t border-divider pt-3">
        <button type="submit" className="button button-quiet px-2">Cerrar sesión</button>
      </form>
    </div>
  );
}

export default function HomePage() {
  if (supabaseConfig()) return <PersistedHome />;
  return (
    <div className="page-frame space-y-12 sm:space-y-16 sm:pt-16">
      <section className="space-y-5" aria-labelledby="titulo-inicio">
        <header className="space-y-3">
          <h1 id="titulo-inicio">¿Qué trámite necesitas?</h1>
          <p className="max-w-prose text-muted">Estás en la vista previa. Abre un ejemplo de beca para ver cómo se organiza una solicitud y qué pasa cuando se necesita tu ayuda.</p>
        </header>
        <Link href="/ejecucion" className="button button-primary w-full sm:w-auto">Ver trámite de ejemplo <ArrowRight size={16} aria-hidden="true" /></Link>
        <Disclosure title="Probar cómo se escribe una solicitud"><RequestForm /></Disclosure>
      </section>
      <section id="mis-tramites" tabIndex={-1} className="space-y-3 border-t border-divider pt-6" aria-labelledby="tramites-guardados">
        <h2 id="tramites-guardados">Mis trámites</h2>
        <p className="text-muted">En la vista previa no se guardan solicitudes.</p>
      </section>
    </div>
  );
}
