"use client";

import { useRouter } from "next/navigation";
import { useState, useTransition } from "react";
import { FilePicker } from "./file-picker";
import { uploadCaseFiles, type UploadFailure } from "./upload-case-files";
import { UploadFeedback } from "./upload-feedback";

export function CaseDocumentForm({ caseId }: Readonly<{ caseId: string }>) {
  const router = useRouter();
  const [files, setFiles] = useState<readonly File[]>([]);
  const [selection, setSelection] = useState(0);
  const [feedback, setFeedback] = useState<{ total: number; failures: UploadFailure[] }>();
  const [pending, startTransition] = useTransition();

  return (
    <form className="panel space-y-4" onSubmit={(event) => {
      event.preventDefault();
      if (!files.length) return;
      setFeedback(undefined);
      startTransition(async () => {
        const failures = await uploadCaseFiles(caseId, files);
        setFeedback({ total: files.length, failures });
        setFiles(failures.filter(({ uncertain }) => !uncertain).map(({ file }) => file));
        setSelection((value) => value + 1);
        router.refresh();
      });
    }}>
      <h2>Añadir documentos</h2>
      <fieldset disabled={pending} className="space-y-4">
        <FilePicker key={selection} initialFiles={files} disabled={pending} title="Añade documentos" hint="PDF, JPG o PNG. Hasta 15 MB por archivo." onFilesChange={setFiles} />
        <button type="submit" className="button button-primary" disabled={pending || files.length === 0}>
          {pending ? "Guardando…" : "Guardar documentos"}
        </button>
      </fieldset>
      {feedback && <UploadFeedback total={feedback.total} failures={feedback.failures} />}
    </form>
  );
}
