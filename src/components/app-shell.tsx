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
      <header className="border-b border-divider">
        <div className="mx-auto flex max-w-6xl items-center justify-between gap-3 px-4 py-2 sm:px-8">
          <Link href="/" className="inline-flex min-h-11 items-center rounded-lg font-display text-2xl tracking-tight" aria-label="ExpedIA, inicio">
            {product.name}<span aria-hidden="true" className="text-primary">.</span>
          </Link>
          <FlowNavigation />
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
