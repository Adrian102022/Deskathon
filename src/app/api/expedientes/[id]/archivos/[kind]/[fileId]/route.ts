import { downloadCaseFile } from "@/lib/documents/storage";
import { BackendError } from "@/lib/supabase/errors";
import { getSession } from "@/lib/supabase/session";

export async function GET(_request: Request, { params }: {
  params: Promise<{ id: string; kind: string; fileId: string }>;
}) {
  const headers = { "Cache-Control": "private, no-store", "X-Content-Type-Options": "nosniff" };
  try {
    const session = await getSession();
    if (!session) throw new BackendError("Inicia sesión para consultar el archivo.", 401);
    const { id, kind, fileId } = await params;
    const { data, name, type } = await downloadCaseFile(session, id, kind, fileId);
    const encodedName = encodeURIComponent(name).replace(/['()*]/g, (char) =>
      `%${char.charCodeAt(0).toString(16).toUpperCase()}`);
    return new Response(data, {
      headers: { ...headers, "Content-Type": type, "Content-Disposition": `attachment; filename*=UTF-8''${encodedName}` },
    });
  } catch (error) {
    if (error instanceof BackendError) return Response.json({ error: error.message }, { status: error.status, headers });
    return Response.json({ error: "El servicio de documentos no está disponible." }, { status: 503, headers });
  }
}
