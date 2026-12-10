"use client";

import { ArrowRight, Paperclip, SendHorizontal } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useRef, useState, useTransition, type FormEvent } from "react";
import { saveCase } from "@/app/expediente-actions";
import { FilePicker } from "@/components/file-picker";
import { UploadFeedback } from "@/components/upload-feedback";
import { uploadCaseFiles, type UploadFailure } from "@/components/upload-case-files";
import { caseLink } from "@/features/cases/presentation";

const suggestions = [
  {
    label: "Solicitar beca de posgrado",
    prompt: "Quiero solicitar una beca de posgrado y saber qué documentos necesito.",
  },
  {
    label: "Renovar pasaporte",
    prompt: "Necesito renovar mi pasaporte, revisar requisitos y preparar los documentos necesarios.",
  },
  {
    label: "Constancia de situación fiscal",
    prompt: "Quiero obtener mi constancia de situación fiscal y guardar el comprobante.",
  },
] as const;

export function RequestForm({ demo = true }: Readonly<{ demo?: boolean }>) {
  const router = useRouter();
  const request = useRef<HTMLTextAreaElement>(null);
  const attempt = useRef<{ id: string; description: string } | null>(null);
  const [files, setFiles] = useState<readonly File[]>([]);
  const [showFiles, setShowFiles] = useState(false);
  const [error, setError] = useState("");
  const [partial, setPartial] = useState<{ id: string; total: number; failures: UploadFailure[] }>();
  const [pending, startTransition] = useTransition();

  async function saveFiles(id: string, selection: readonly File[], remaining: UploadFailure[] = [], total = selection.length) {
    const failures = [...remaining, ...await uploadCaseFiles(id, selection)];
    if (failures.length) {
      setPartial({ id, total, failures });
      return;
    }
    setPartial(undefined);
    router.push(caseLink("/ejecucion", id));
    router.refresh();
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    if (demo) {
      router.push("/ejecucion");
      return;
    }

    const description = request.current?.value.trim() ?? "";
    if (!description) {
      setError("Escribe qué trámite necesitas antes de continuar.");
      request.current?.focus();
      return;
    }

    const id = attempt.current?.description === description ? attempt.current.id : crypto.randomUUID();
    attempt.current = { id, description };
    setError("");
    startTransition(async () => {
      try {
        const result = await saveCase(id, description);
        if (!result.id) {
          setError(result.error ?? "No se pudo guardar el expediente. Intenta de nuevo.");
          return;
        }
        await saveFiles(result.id, files);
      } catch {
        setError("No pudimos confirmar el guardado. Vuelve a intentarlo con la misma solicitud.");
      }
    });
  }

  if (partial) {
    const retry = partial.failures.filter(({ uncertain }) => !uncertain).map(({ file }) => file);
    return (
      <section className="panel space-y-4" aria-labelledby="borrador-guardado">
        <h2 id="borrador-guardado">Tu borrador ya se guardó</h2>
        <UploadFeedback total={partial.total} failures={partial.failures} />
        <div className="flex flex-wrap gap-2">
          <Link href={caseLink("/ejecucion", partial.id)} className="button button-primary">
            Abrir expediente <ArrowRight size={16} aria-hidden="true" />
          </Link>
          {retry.length > 0 && (
            <button
              type="button"
              className="button button-secondary"
              disabled={pending}
              onClick={() => {
                startTransition(() =>
                  saveFiles(partial.id, retry, partial.failures.filter(({ uncertain }) => uncertain), partial.total),
                );
              }}
            >
              {pending ? "Guardando…" : "Reintentar archivos pendientes"}
            </button>
          )}
        </div>
      </section>
    );
  }

  return (
    <form className="space-y-4" onSubmit={submit} aria-busy={pending}>
      <fieldset disabled={pending} className="min-w-0 space-y-3">
        <div className="rounded-2xl border border-outline bg-panel p-3 transition-colors focus-within:border-primary sm:p-4">
          <label htmlFor="solicitud" className="sr-only">
            Escribe tu solicitud
          </label>
          <textarea
            ref={request}
            id="solicitud"
            rows={3}
            required={!demo}
            maxLength={2000}
            className="w-full min-w-0 resize-y bg-transparent text-base leading-6 text-ink placeholder:text-muted focus:outline-none"
            placeholder={suggestions[0].prompt}
            aria-describedby={error ? "solicitud-ayuda solicitud-error" : "solicitud-ayuda"}
            onInput={() => {
              if (error) setError("");
            }}
          />

          <div className="mt-3 flex flex-wrap items-center justify-between gap-2 border-t border-divider pt-3">
            <button
              type="button"
              aria-expanded={showFiles}
              onClick={() => setShowFiles((prev) => !prev)}
              className="button button-quiet min-h-10 px-2.5 text-xs sm:text-sm"
            >
              <Paperclip size={15} className="text-primary" aria-hidden="true" />
              <span>
                {files.length > 0
                  ? `${files.length} ${files.length === 1 ? "documento adjunto" : "documentos adjuntos"}`
                  : "Adjuntar documentos"}
              </span>
            </button>

            <button
              type="submit"
              disabled={pending}
              className="button button-primary min-h-10 shrink-0 px-4 text-sm"
            >
              <span>{demo ? "Abrir ejemplo guiado" : pending ? "Guardando…" : "Iniciar solicitud"}</span>
              {demo ? <ArrowRight size={16} aria-hidden="true" /> : <SendHorizontal size={16} aria-hidden="true" />}
            </button>
          </div>
        </div>

        {showFiles && (
          <div className="result-reveal rounded-2xl border border-divider bg-panel p-4">
            <FilePicker
              title={demo ? "Archivos de prueba" : "Añade los documentos que ya tengas"}
              hint="PDF, JPG o PNG. Hasta 15 MB por archivo."
              disabled={pending}
              initialFiles={files}
              onFilesChange={demo ? undefined : setFiles}
            />
          </div>
        )}

        <div className="flex flex-wrap items-center gap-2 pt-1">
          <span className="text-xs font-medium text-muted">Ejemplos:</span>
          {suggestions.map((item) => (
            <button
              key={item.label}
              type="button"
              className="chip-action min-h-9 rounded-full border border-divider bg-panel px-3 py-1.5 text-xs font-medium text-muted hover:border-primary/60 hover:bg-tint hover:text-ink"
              onClick={() => {
                if (!request.current) return;
                request.current.value = item.prompt;
                setError("");
                request.current.focus();
              }}
            >
              {item.label}
            </button>
          ))}
        </div>
      </fieldset>

      {error && (
        <p id="solicitud-error" role="alert" className="save-feedback rounded-xl border border-error/25 bg-error-soft p-3 text-sm text-error">
          {error}
        </p>
      )}

      <p id="solicitud-ayuda" className="text-xs text-muted">
        {demo
          ? "En la vista previa puedes probar cómo se redacta una solicitud. Al continuar abrirás el ejemplo de beca."
          : "Al iniciar se crea un borrador privado en tu cuenta."}
      </p>
    </form>
  );
}
