import type { ReactNode } from "react";
import { DetailList } from "@/components/procedure-ui";

interface ApprovalDocumentProps {
  readonly status: string;
  readonly action: string;
  readonly recipient: string;
  readonly deadline?: string;
  readonly consequences: string;
  readonly fields?: readonly { label: string; value: ReactNode }[];
  readonly attachments?: ReactNode;
  readonly children: ReactNode;
}

export function ApprovalDocument({
  status, action, recipient, deadline, consequences, fields, attachments, children,
}: ApprovalDocumentProps) {
  return (
    <article id="revision-autorizacion" tabIndex={-1} aria-labelledby="accion-prevista"
      className="scroll-mt-4 rounded-xl border border-divider bg-panel px-4 pb-5 pt-5 sm:px-8 sm:pb-7 sm:pt-7">
      <header className="space-y-2 border-b border-divider pb-5">
        <p className="text-sm font-semibold text-warning">{status}</p>
        <h2 id="accion-prevista" className="font-display text-[1.65rem] font-normal">Acción que estás revisando</h2>
        <p className="wrap-anywhere whitespace-pre-wrap text-ink">{action}</p>
      </header>
      <div className="space-y-5 py-5">
        <DetailList columns={2} items={[
          { label: "Destinatario", value: recipient },
          ...(deadline ? [{ label: "Puedes decidir hasta", value: deadline }] : []),
        ]} />
        {fields && (
          <section className="space-y-2 border-t border-divider pt-4" aria-labelledby="datos-accion">
            <h3 id="datos-accion" className="font-semibold">Datos que se usarán</h3>
            {fields.length ? <DetailList columns={2} items={fields} /> : <p className="text-sm text-muted">Esta acción no incluye campos de datos.</p>}
          </section>
        )}
        {attachments !== undefined && (
          <section className="space-y-2 border-t border-divider pt-4" aria-labelledby="archivos-accion">
            <h3 id="archivos-accion" className="font-semibold">Archivos incluidos</h3>
            {attachments}
          </section>
        )}
        <section className="space-y-2 border-t border-divider pt-4" aria-labelledby="consecuencias">
          <h3 id="consecuencias" className="font-semibold">Qué pasa después</h3>
          <p className="text-sm text-muted">{consequences}</p>
        </section>
      </div>
      {children}
    </article>
  );
}
