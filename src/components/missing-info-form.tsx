"use client";

import { ArrowRight } from "lucide-react";
import { useRouter } from "next/navigation";
import { useRef, useState } from "react";
import { FilePicker } from "@/components/file-picker";

export function MissingInfoForm() {
  const router = useRouter();
  const account = useRef<HTMLInputElement>(null);
  const [accountError, setAccountError] = useState(false);

  return (
    <form
      autoComplete="off"
      noValidate
      className="panel space-y-6"
      onSubmit={(event) => {
        event.preventDefault();
        if (account.current?.validity.patternMismatch) {
          setAccountError(true);
          account.current.focus();
          return;
        }
        router.push("/autorizacion");
      }}
    >
      <div className="grid gap-5 sm:grid-cols-2">
        <div>
          <label htmlFor="clabe" className="mb-2 block text-sm font-semibold text-ink">
            CLABE interbancaria
          </label>
          <input
            ref={account}
            id="clabe"
            type="text"
            inputMode="numeric"
            pattern="[0-9]{18}"
            maxLength={18}
            placeholder="18 dígitos"
            className="control font-mono tabular-nums aria-invalid:border-error"
            aria-invalid={accountError}
            aria-describedby={accountError ? "clabe-ayuda clabe-error" : "clabe-ayuda"}
            onInput={() => setAccountError(false)}
          />
          <p id="clabe-ayuda" className="mt-1.5 text-xs text-muted">
            18 dígitos, sin espacios.
          </p>
          {accountError && (
            <p id="clabe-error" role="alert" className="mt-1.5 text-sm text-error">
              Escribe los 18 dígitos de la CLABE o deja el campo vacío para continuar con el ejemplo.
            </p>
          )}
        </div>
        <div>
          <label htmlFor="banco" className="mb-2 block text-sm font-semibold text-ink">
            Institución bancaria
          </label>
          <select id="banco" className="control" defaultValue="">
            <option value="">Selecciona un banco</option>
            <option>BBVA México</option>
            <option>Banorte</option>
            <option>Citibanamex</option>
            <option>Santander México</option>
            <option>Otro banco</option>
          </select>
        </div>
      </div>
      <div>
        <p className="mb-2 text-sm font-semibold text-ink">Carta de postulación institucional</p>
        <FilePicker
          title="Selecciona un PDF de prueba"
          hint="Hasta 15 MB. En un trámite real, la carta debe estar firmada por tu coordinación académica."
          format="pdf"
        />
      </div>
      <div className="flex flex-col gap-3 border-t border-divider pt-5 sm:flex-row sm:items-center sm:justify-between">
        <p className="max-w-[28ch] text-xs text-muted sm:text-sm">
          Usa datos de prueba. Esta pantalla no envía información.
        </p>
        <button type="submit" className="button button-primary shrink-0">
          <span>Continuar a revisión</span>
          <ArrowRight size={16} aria-hidden="true" />
        </button>
      </div>
    </form>
  );
}
