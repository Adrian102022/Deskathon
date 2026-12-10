"use client";

import Link from "next/link";
import { usePathname, useSearchParams } from "next/navigation";
import { caseLink } from "@/features/cases/presentation";

const steps = [
  { href: "/", label: "Inicio" },
  { href: "/ejecucion", label: "Seguimiento" },
  { href: "/datos-faltantes", label: "Datos faltantes", liveLabel: "Documentos" },
  { href: "/autorizacion", label: "Autorización" },
  { href: "/completado", label: "Resultado" },
] as const;

export function FlowNavigation({ demo }: Readonly<{ demo: boolean }>) {
  const pathname = usePathname();
  const caseId = useSearchParams().get("caso");
  const visibleSteps = demo || caseId ? steps : steps.slice(0, 1);

  return (
    <nav aria-label="Flujo del trámite" className="col-span-2 lg:col-span-1 lg:col-start-2 lg:row-start-1">
      <ul className="flex flex-wrap items-center gap-1 py-1 lg:justify-center">
        {visibleSteps.map((step) => (
          <li key={step.href}>
            <Link
              href={!demo && caseId && step.href !== "/" ? caseLink(step.href, caseId) : step.href}
              aria-current={pathname === step.href ? "page" : undefined}
              className="nav-link inline-flex min-h-11 items-center rounded-lg px-2.5 text-sm font-medium text-muted hover:bg-tint hover:text-ink aria-[current=page]:bg-primary-soft aria-[current=page]:font-semibold aria-[current=page]:text-primary"
            >
              {!demo && "liveLabel" in step ? step.liveLabel : step.label}
            </Link>
          </li>
        ))}
      </ul>
    </nav>
  );
}
