import { uploadDocument } from "@/lib/documents/storage";
import { readFileBody } from "@/lib/documents/validation";
import { BackendError, requireUuid } from "@/lib/supabase/errors";
import { getSession } from "@/lib/supabase/session";

export async function POST(request: Request, { params }: { params: Promise<{ id: string }> }) {
  try {
    const session = await getSession();
    if (!session) throw new BackendError("Inicia sesión para añadir documentos.", 401);
    const { id } = await params;
    const name = request.headers.get("x-expedia-filename");
    if (!name || request.headers.get("sec-fetch-site") === "cross-site") {
      throw new BackendError("La solicitud de archivo no es válida.", 400);
    }
    let fileName: string;
    try {
      fileName = decodeURIComponent(name);
    } catch {
      throw new BackendError("El nombre del archivo no es válido.", 400);
    }
    const fileId = await uploadDocument(session, requireUuid(id), {
      fileName, claimedType: request.headers.get("content-type") ?? "", bytes: await readFileBody(request),
    });
    return Response.json({ id: fileId }, { status: 201 });
  } catch (error) {
    if (error instanceof BackendError) return Response.json({ error: error.message }, { status: error.status });
    return Response.json({ error: "El servicio de documentos no está disponible." }, { status: 503 });
  }
}
