import type { UploadFailure } from "./upload-case-files";

export function UploadFeedback({ total, failures }: Readonly<{ total: number; failures: readonly UploadFailure[] }>) {
  if (!failures.length) {
    return (
      <p role="status" className="save-feedback rounded-xl border border-success/25 bg-success-soft p-3 text-sm text-success">
        {total === 1 ? "Archivo guardado." : "Archivos guardados."}
      </p>
    );
  }

  const saved = total - failures.length;
  return (
    <div role="alert" className="save-feedback space-y-2 rounded-xl border border-error/25 bg-error-soft p-3 text-sm text-error">
      <p className="font-semibold">
        {saved} de {total} archivos con guardado confirmado.
      </p>
      <ul className="list-disc space-y-1 pl-5">
        {failures.map(({ file, message, uncertain }, index) => (
          <li key={`${file.name}-${index}`} className="wrap-anywhere">
            <strong>{file.name}</strong> ·{" "}
            {uncertain ? "Revisa si aparece en tus documentos antes de volver a subirlo." : message}
          </li>
        ))}
      </ul>
    </div>
  );
}
