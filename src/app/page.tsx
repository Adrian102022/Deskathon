import Link from "next/link";
import { ChevronRight } from "lucide-react";
import { redirect } from "next/navigation";
import { signOut } from "@/app/acceso/actions";
import { RequestForm } from "@/components/request-form";
import { StatusBadge } from "@/components/procedure-ui";
import { listCases } from "@/features/cases/persistence";
import { caseLink, caseStatusLabels } from "@/features/cases/presentation";
import { supabaseConfig } from "@/lib/supabase/config";
import { getSession } from "@/lib/supabase/session";

async function PersistedHome() {
  const session = await getSession();
  if (!session) redirect("/acceso");
  const records = await listCases(session);

  return (
    <div className="page-frame space-y-9 sm:space-y-12">
      <section aria-labelledby="titulo-inicio" className="space-y-5">
        <header className="space-y-3">
          <h1 id="titulo-inicio">¿Qué trámite necesitas?</h1>
          <p className="max-w-prose text-muted">Describe lo que quieres hacer. Puedes empezar solo con tu solicitud y añadir los documentos después.</p>
        </header>
        <RequestForm demo={false} />
      </section>
      <section className="space-y-3" aria-labelledby="tramites-guardados">
        <h2 id="tramites-guardados">Mis expedientes</h2>
        {records.length > 0 ? (
          <ul className="divide-y divide-divider rounded-[14px] border border-divider bg-panel">
            {records.map((record) => (
              <li key={record.id}>
                <Link href={caseLink("/ejecucion", record.id)} className="case-row flex min-h-11 flex-wrap items-center gap-3 rounded-lg p-4 hover:bg-tint">
                  <h3 className="min-w-0 flex-1 wrap-anywhere font-semibold">{record.request.split("\n")[0].slice(0, 140)}</h3>
                  <StatusBadge tone={caseStatusLabels[record.status].tone}>{caseStatusLabels[record.status].label}</StatusBadge>
                  <ChevronRight size={18} className="shrink-0 text-primary" aria-hidden="true" />
                </Link>
              </li>
            ))}
          </ul>
        ) : <p className="text-muted">Aquí aparecerán los expedientes que guardes.</p>}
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
    <div className="page-frame space-y-6 sm:pt-16">
      <header className="space-y-3">
        <h1>¿Qué trámite necesitas?</h1>
        <p className="max-w-prose text-muted">Explora una solicitud de beca para ver cómo se organiza un trámite, qué datos se podrían pedirte y dónde aparece el resultado.</p>
      </header>
      <RequestForm />
    </div>
  );
}
