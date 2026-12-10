import "server-only";

import { createServerClient } from "@supabase/ssr";
import { cookies } from "next/headers";
import { cache } from "react";
import { supabaseConfig } from "./config";

export async function createSessionClient() {
  const config = supabaseConfig();
  if (!config) return null;

  const cookieStore = await cookies();
  return createServerClient(config.url, config.publishableKey, {
    cookieOptions: { httpOnly: true, sameSite: "lax" },
    cookies: {
      getAll: () => cookieStore.getAll(),
      setAll(values) {
        try {
          for (const { name, value, options } of values) cookieStore.set(name, value, options);
        } catch {
          // Server Components cannot write cookies. src/proxy.ts handles refresh.
        }
      },
    },
  });
}

export const getSession = cache(async () => {
  const db = await createSessionClient();
  if (!db) return null;

  const { data, error } = await db.auth.getUser();
  if (error && error.name !== "AuthSessionMissingError" && error.status !== 401 && error.status !== 403) {
    throw new Error("No se pudo comprobar la sesión de Supabase.");
  }
  return data.user && !error ? { db, user: data.user } : null;
});

export type Session = NonNullable<Awaited<ReturnType<typeof getSession>>>;
