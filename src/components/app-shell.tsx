import Link from "next/link";
import type { ReactNode } from "react";
import { LogOut, Plus, ShieldCheck } from "lucide-react";
import { signOut } from "@/app/acceso/actions";
import { AssistantMark } from "@/components/assistant-mark";
import { FlowNavigation } from "@/components/flow-navigation";
import { StatusBadge } from "@/components/procedure-ui";
import { product } from "@/config/product";

export function AppShell({
  children,
  demo,
  signedIn = false,
}: Readonly<{
  children: ReactNode;
  demo: boolean;
  signedIn?: boolean;
}>) {
  const showWorkspaceChrome = demo || signedIn;

  return (
    <div className="flex min-h-dvh flex-col bg-surface text-ink">
      <a
        href="#contenido"
        className="sr-only z-50 focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:rounded-xl focus:border focus:border-cyan focus:bg-panel focus:px-4 focus:py-2.5 focus:text-sm focus:font-semibold"
      >
        Ir al contenido
      </a>

      <header className="sticky top-0 z-20 border-b border-divider bg-panel/95 backdrop-blur-sm">
        <div className="mx-auto flex h-14 max-w-[90rem] items-center justify-between gap-3 px-4 sm:px-6">
          <div className="flex min-w-0 items-center gap-3">
            <Link
              href="/"
              className="inline-flex min-h-11 items-center gap-2.5 rounded-xl pr-2 font-display text-lg font-semibold tracking-tight text-ink"
              aria-label="ExpedIA, inicio"
            >
              <AssistantMark size={30} active />
              <span>{product.name}</span>
            </Link>
            <span className="hidden text-divider sm:inline" aria-hidden="true">•</span>
            <div className="hidden sm:block">
              <StatusBadge tone={demo ? "blue" : "green"} pulse={!demo}>
                {demo ? "Vista previa interactiva" : "Asistente listo"}
              </StatusBadge>
            </div>
          </div>

          <div className="flex items-center gap-2">
            {showWorkspaceChrome && (
              <Link href="/#solicitar" className="button button-primary min-h-9 px-3.5 py-1.5 text-xs sm:min-h-10 sm:px-4 sm:text-sm">
                <Plus size={16} aria-hidden="true" />
                <span>Iniciar trámite</span>
              </Link>
            )}
            {signedIn && (
              <form action={signOut} className="lg:hidden">
                <button type="submit" className="button button-quiet min-h-9 px-2.5 text-xs" aria-label="Cerrar sesión">
                  <LogOut size={16} aria-hidden="true" />
                  <span className="hidden sm:inline">Salir</span>
                </button>
              </form>
            )}
          </div>
        </div>
      </header>

      <div className="mx-auto flex w-full max-w-[90rem] flex-1">
        {showWorkspaceChrome && (
          <aside
            aria-label="Barra lateral del asistente"
            className="hidden w-56 shrink-0 flex-col justify-between border-r border-divider bg-panel/60 p-4 lg:flex xl:w-64"
          >
            <div className="space-y-6">
              <div className="rounded-xl border border-divider bg-tint/60 p-3">
                <div className="flex items-center gap-2.5">
                  <AssistantMark size={34} active />
                  <div className="min-w-0">
                    <p className="font-display text-sm font-semibold leading-tight text-ink">{product.name}</p>
                    <p className="text-xs text-muted">Asistente de trámites</p>
                  </div>
                </div>
              </div>

              <FlowNavigation demo={demo} variant="sidebar" />
            </div>

            <div className="space-y-3 border-t border-divider pt-4">
              <div className="rounded-xl border border-divider bg-surface/80 p-3 text-xs">
                <div className="flex items-center gap-2 font-semibold text-ink">
                  <ShieldCheck size={15} className="shrink-0 text-cyan" aria-hidden="true" />
                  <span>{demo ? "Modo de ejemplo" : "Expediente privado"}</span>
                </div>
                <p className="mt-1 leading-relaxed text-muted">
                  {demo
                    ? "Explora un trámite guiado sin guardar datos personales."
                    : "Tus documentos y autorizaciones están protegidos por sesión."}
                </p>
              </div>
              {signedIn && (
                <form action={signOut}>
                  <button type="submit" className="button button-quiet w-full justify-start px-3 text-xs">
                    <LogOut size={15} aria-hidden="true" />
                    <span>Cerrar sesión</span>
                  </button>
                </form>
              )}
            </div>
          </aside>
        )}

        <main id="contenido" tabIndex={-1} className={`flex min-w-0 flex-1 flex-col ${showWorkspaceChrome ? "pb-20 lg:pb-0" : ""}`}>
          {children}
        </main>
      </div>

      {demo && (
        <footer className="border-t border-divider px-4 py-4 pb-20 text-center text-xs text-muted lg:pb-4">
          Los trámites de esta vista previa son ejemplos de demostración. Ningún documento se envía a instituciones.
        </footer>
      )}

      {showWorkspaceChrome && <FlowNavigation demo={demo} variant="bottom" />}
    </div>
  );
}
