export interface UploadFailure {
  readonly file: File;
  readonly message: string;
  readonly uncertain: boolean;
}

export async function uploadCaseFiles(caseId: string, files: readonly File[]) {
  const errors: UploadFailure[] = [];
  for (const file of files) {
    try {
      const response = await fetch(`/api/expedientes/${caseId}/documentos`, {
        method: "POST",
        headers: {
          "Content-Type": file.type || "application/octet-stream",
          "X-Expedia-Filename": encodeURIComponent(file.name),
        },
        body: file,
      });
      if (!response.ok) {
        const body = await response.json().catch(() => null) as { error?: string } | null;
        errors.push({ file, message: body?.error ?? "No se pudo guardar el archivo.", uncertain: response.status >= 500 });
      }
    } catch {
      errors.push({ file, message: "Se perdió la conexión durante la carga.", uncertain: true });
    }
  }
  return errors;
}
