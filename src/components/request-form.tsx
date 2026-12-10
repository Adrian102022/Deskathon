"use client";

import { ArrowRight, ShieldCheck } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useRef, useState, useTransition, type FormEvent } from "react";
import { saveCase } from "@/app/expediente-actions";
import { FilePicker } from "@/components/file-picker";
import { Disclosure } from "@/components/procedure-ui";
import { UploadFeedback } from "@/components/upload-feedback";
import { uploadCaseFiles, type UploadFailure } from "@/components/upload-case-files";
import { caseLink } from "@/features/cases/presentation";

const example = "Quiero solicitar una beca de posgrado y saber qué documentos necesito.";

export function RequestForm({ demo = true }: Readonly<{ demo?: boolean }>) {
  const router = useRouter();
  const request = useRef<HTMLTextAreaElement>(null);
  const attempt = useRef<{ id: string; description: string } | null>(null);
  const [files, setFiles] = useState<readonly File[]>([]);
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
            <button type="button" className="button button-secondary" disabled={pending} onClick={() => {
              startTransition(() => saveFiles(partial.id, retry, partial.failures.filter(({ uncertain }) => uncertain), partial.total));
            }}>
              {pending ? "Guardando…" : "Reintentar archivos pendientes"}
            </button>
          )}
        </div>
      </section>
    );
  }

  return (
    <form className="panel space-y-5" onSubmit={submit} aria-busy={pending}>
      <fieldset disabled={pending} className="min-w-0 space-y-4">
        <div>
          <label htmlFor="solicitud" className="mb-2 block font-semibold">Cuéntanos qué quieres resolver</label>
          <textarea
            ref={request}
            id="solicitud"
            rows={4}
            required={!demo}
            maxLength={2000}
            className="control resize-y"
            placeholder={example}
            aria-describedby={error ? "solicitud-ayuda solicitud-error" : "solicitud-ayuda"}
            onInput={() => { if (error) setError(""); }}
          />
          <button type="button" className="button button-quiet px-2 text-primary" onClick={() => {
            if (!request.current) return;
            request.current.value = example;
            setError("");
            request.current.focus();
          }}>
            Usar el ejemplo de beca
          </button>
        </div>
        <Disclosure title="Añadir documentos (opcional)">
          <FilePicker
            title={demo ? "Elige archivos de prueba" : "Elige tus archivos"}
            hint="PDF, JPG o PNG. Hasta 15 MB por archivo."
            disabled={pending}
            onFilesChange={demo ? undefined : setFiles}
          />
        </Disclosure>
      </fieldset>
      {error && <p id="solicitud-error" role="alert" className="save-feedback rounded-lg bg-error-soft p-3 text-sm text-error">{error}</p>}
      <div className="flex flex-col-reverse gap-3 border-t border-divider pt-4 sm:flex-row sm:items-center sm:justify-between">
        <p id="solicitud-ayuda" className="flex max-w-sm items-start gap-2 text-sm text-muted">
          <ShieldCheck size={17} className="mt-0.5 shrink-0 text-primary" aria-hidden="true" />
          {demo ? "La vista previa abre un ejemplo de beca. Tu texto y tus archivos se quedan en esta pantalla." : "Tu solicitud se guarda como borrador privado."}
        </p>
        <button type="submit" disabled={pending} className="button button-primary shrink-0">
          {demo ? "Ver trámite de ejemplo" : pending ? "Guardando…" : "Crear expediente"} <ArrowRight size={16} aria-hidden="true" />
        </button>
      </div>
    </form>
  );
}
