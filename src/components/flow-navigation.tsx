import Link from "next/link";

export function FlowNavigation() {
  return (
    <nav aria-label="Principal">
      <Link href="/#mis-tramites" className="button button-quiet px-2">Mis trámites</Link>
    </nav>
  );
}
