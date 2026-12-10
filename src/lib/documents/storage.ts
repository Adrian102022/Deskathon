import "server-only";

import type { Artifact } from "@/types";
import { findCase } from "@/features/cases/persistence";
import { createAdminClient } from "@/lib/supabase/admin";
import { BackendError, readResult, requireUuid } from "@/lib/supabase/errors";
import type { Session } from "@/lib/supabase/session";
import { validateFile } from "./validation";

const bucket = "expedia-files";
type FileTable = "case_documents" | "artifacts";
type FileData = { fileName: string; claimedType: string; bytes: Buffer };
interface FileRow { id: string; object_key: string; file_name: string; media_type: string }

async function persistFile(table: FileTable, attributes: Record<string, string>, file: FileData) {
  const metadata = validateFile(file.fileName, file.claimedType, file.bytes);
  const db = createAdminClient();
  const storage = db.storage.from(bucket);
  const { data: reservation, error: reserveError } = await db.from(table).insert({
    ...attributes,
    file_name: metadata.fileName,
    media_type: metadata.mediaType,
    byte_size: metadata.size,
    sha256: metadata.sha256,
  }).select("id,object_key").single<{ id: string; object_key: string }>();

  if (reserveError || !reservation) throw new BackendError("No se pudo reservar el archivo.", 503);
  const { id, object_key: path } = reservation;
  const { error: uploadError } = await storage.upload(path, file.bytes, {
    contentType: metadata.mediaType,
    upsert: false,
  });
  if (!uploadError) {
    const finalized = await db.from(table).update({ storage_state: "ready" })
      .eq("id", id).eq("storage_state", "pending").select("id").maybeSingle();
    if (!finalized.error && finalized.data) return id;
  }

  // Compare-and-delete only a pending reservation. If finalization committed but
  // its response was lost, do not delete the already-visible object.
  const cleanup = await db.from(table).delete().eq("id", id).eq("storage_state", "pending").select("id").maybeSingle();
  if (cleanup.data) {
    const { error } = await storage.remove([path]);
    if (error) console.warn("ExpedIA: archivo privado pendiente de reconciliación.", id);
  } else if (!cleanup.error) {
    const current = await db.from(table).select("id").eq("id", id).eq("storage_state", "ready").maybeSingle();
    if (current.data) return id;
  }
  if (cleanup.error) console.warn("ExpedIA: reserva de archivo pendiente de reconciliación.", id);
  throw new BackendError("No se pudo terminar de guardar el archivo.", 503);
}

export async function uploadDocument(session: Session, caseId: string, file: FileData) {
  const record = await findCase(session, caseId);
  if (!record) throw new BackendError("No se encontró el expediente.", 404);
  return persistFile("case_documents", { case_id: record.id, uploaded_by: session.user.id }, file);
}

export async function saveArtifact(input: FileData & {
  caseId: string; taskId?: string; sourceId: string; kind: Artifact["kind"];
}) {
  return persistFile("artifacts", {
    case_id: requireUuid(input.caseId), source_id: requireUuid(input.sourceId), kind: input.kind,
    ...(input.taskId ? { task_id: requireUuid(input.taskId) } : {}),
  }, input);
}

export async function downloadCaseFile(session: Session, caseId: string, kind: string, fileId: string) {
  if (kind !== "documents" && kind !== "artifacts") throw new BackendError("No se encontró el archivo.", 404);
  const result = await session.db.from(kind === "documents" ? "case_documents" : "artifacts")
    .select("id,object_key,file_name,media_type")
    .eq("case_id", requireUuid(caseId)).eq("id", requireUuid(fileId)).eq("storage_state", "ready").maybeSingle<FileRow>();
  const record = readResult(result);
  if (!record) throw new BackendError("No se encontró el archivo.", 404);

  const { data, error } = await session.db.storage.from(bucket).download(record.object_key);
  if (error || !data) throw new BackendError("El archivo no está disponible.", 503);
  return { data, name: record.file_name, type: record.media_type };
}
