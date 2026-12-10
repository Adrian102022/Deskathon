"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { Compass, FolderKanban, Home, PlusCircle } from "lucide-react";

interface NavItem {
  readonly href: string;
  readonly label: string;
  readonly mobileLabel: string;
  readonly icon: "home" | "cases" | "example" | "new";
  readonly matches: readonly string[];
}

const icons = {
  home: Home,
  cases: FolderKanban,
  example: Compass,
  new: PlusCircle,
} as const;

function buildItems(demo: boolean): readonly NavItem[] {
  if (demo) {
    return [
      { href: "/", label: "Inicio", mobileLabel: "Inicio", icon: "home", matches: ["/"] },
      { href: "/#mis-tramites", label: "Mis trámites", mobileLabel: "Trámites", icon: "cases", matches: [] },
      { href: "/ejecucion", label: "Ejemplo guiado", mobileLabel: "Ejemplo", icon: "example", matches: ["/ejecucion", "/datos-faltantes", "/autorizacion", "/completado"] },
    ];
  }

  return [
    { href: "/", label: "Inicio", mobileLabel: "Inicio", icon: "home", matches: ["/"] },
    { href: "/#mis-tramites", label: "Mis trámites", mobileLabel: "Trámites", icon: "cases", matches: [] },
    { href: "/#solicitar", label: "Solicitar trámite", mobileLabel: "Solicitar", icon: "new", matches: ["/ejecucion", "/datos-faltantes", "/autorizacion", "/completado"] },
  ];
}

export function FlowNavigation({ demo = true, variant = "sidebar" }: Readonly<{
  demo?: boolean;
  variant?: "sidebar" | "bottom";
}>) {
  const pathname = usePathname();
  const items = buildItems(demo);

  if (variant === "bottom") {
    return (
      <nav
        aria-label="Navegación móvil"
        className="fixed inset-x-0 bottom-0 z-30 border-t border-divider bg-panel/95 backdrop-blur-md lg:hidden"
      >
        <ul className="mx-auto grid max-w-md grid-cols-3 px-2 pb-[max(0.35rem,env(safe-area-inset-bottom))] pt-1">
          {items.map((item) => {
            const Icon = icons[item.icon];
            const active = item.matches.includes(pathname);
            return (
              <li key={item.href}>
                <Link
                  href={item.href}
                  aria-current={active ? "page" : undefined}
                  className={`nav-link flex min-h-12 flex-col items-center justify-center gap-1 rounded-xl px-2 py-1.5 text-[11px] font-semibold ${
                    active ? "text-cyan" : "text-muted hover:text-ink"
                  }`}
                >
                  <Icon size={18} strokeWidth={1.75} aria-hidden="true" />
                  <span>{item.mobileLabel}</span>
                </Link>
              </li>
            );
          })}
        </ul>
      </nav>
    );
  }

  return (
    <nav aria-label="Principal" className="space-y-1">
      {items.map((item) => {
        const Icon = icons[item.icon];
        const active = item.matches.includes(pathname);
        return (
          <Link
            key={item.href}
            href={item.href}
            aria-current={active ? "page" : undefined}
            className={`nav-link flex min-h-11 items-center gap-3 rounded-xl px-3 py-2.5 text-sm font-medium ${
              active
                ? "bg-primary-soft text-ink ring-1 ring-primary/35"
                : "text-muted hover:bg-tint hover:text-ink"
            }`}
          >
            <Icon size={17} strokeWidth={1.75} className={active ? "text-cyan" : "text-muted"} aria-hidden="true" />
            <span>{item.label}</span>
          </Link>
        );
      })}
    </nav>
  );
}
