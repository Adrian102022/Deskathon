import Link from "next/link";
import type { ReactNode } from "react";
import { FlowNavigation } from "@/components/flow-navigation";
import { product } from "@/config/product";

export function AppShell({ children, demo }: Readonly<{ children: ReactNode; demo: boolean }>) {
  return (
    <div className="flex min-h-dvh flex-col">
      <a href="#contenido" className="sr-only z-10 focus:not-sr-only focus:absolute focus:m-3 focus:rounded-lg focus:bg-panel focus:p-3">
        Ir al contenido
      </a>
      <header className="border-b border-divider bg-panel">
        <div className="mx-auto grid max-w-6xl grid-cols-[1fr_auto] items-center gap-x-3 px-4 py-2 sm:px-8 lg:grid-cols-[1fr_auto_1fr]">
          <Link href="/" className="col-start-1 row-start-1 inline-flex min-h-11 w-fit items-center gap-2.5 rounded-lg font-display text-lg font-bold tracking-tight">
            <span aria-hidden="true" className="grid size-8 place-items-center rounded-lg border border-primary/50 bg-primary-soft text-base text-primary">E</span>
            {product.name}
          </Link>
          <FlowNavigation demo={demo} />
          {demo && <span className="col-start-2 row-start-1 justify-self-end rounded-full bg-inset px-3 py-1 text-xs font-semibold text-muted lg:col-start-3">Vista previa</span>}
        </div>
      </header>
      <main id="contenido" tabIndex={-1} className="flex flex-1 flex-col">{children}</main>
      {demo && (
        <footer className="border-t border-divider px-4 py-5 text-center text-sm text-muted">
          Los trámites de esta vista son ejemplos.
        </footer>
      )}
    </div>
  );
}
