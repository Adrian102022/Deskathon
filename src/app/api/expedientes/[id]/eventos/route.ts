import { engineBaseUrlFromEnv } from "@/lib/engine/resume";
import { BackendError, requireUuid } from "@/lib/supabase/errors";
import { getSession } from "@/lib/supabase/session";

export async function GET(request: Request, { params }: RouteContext<"/api/expedientes/[id]/eventos">) {
  let id: string;
  try {
    id = requireUuid((await params).id);
  } catch (error) {
    if (error instanceof BackendError) return new Response(null, { status: 400 });
    throw error;
  }

  const engineUrl = engineBaseUrlFromEnv();
  if (!engineUrl) return new Response(null, { status: 503 });

  const session = await getSession();
  if (!session) return new Response(null, { status: 401 });
  const { data: { session: credentials } } = await session.db.auth.getSession();
  if (!credentials?.access_token) return new Response(null, { status: 401 });

  const headers = new Headers({
    Accept: "text/event-stream",
    Authorization: `Bearer ${credentials.access_token}`,
  });
  const cursor = request.headers.get("Last-Event-ID");
  if (cursor) headers.set("Last-Event-ID", cursor);

  try {
    const upstream = await fetch(`${engineUrl}/v1/cases/${id}/events`, {
      headers,
      signal: request.signal,
      cache: "no-store",
      redirect: "error",
    });
    if (!upstream.ok) return new Response(null, { status: upstream.status });
    if (!upstream.body || !upstream.headers.get("Content-Type")?.startsWith("text/event-stream")) {
      return new Response(null, { status: 502 });
    }
    return new Response(upstream.body, {
      headers: {
        "Content-Type": "text/event-stream; charset=utf-8",
        "Cache-Control": "no-store, no-transform",
        "X-Accel-Buffering": "no",
      },
    });
  } catch {
    return new Response(null, { status: 502 });
  }
}
