"use server";

import { redirect } from "next/navigation";
import { createSessionClient } from "@/lib/supabase/session";

export async function signIn(_previous: string | null, form: FormData): Promise<string | null> {
  const email = form.get("email");
  const password = form.get("password");
  if (typeof email !== "string" || typeof password !== "string" || !email.trim() || !password
    || email.length > 254 || password.length > 1024) return "Revisa tu correo y contraseña.";

  const db = await createSessionClient();
  if (!db) return "El acceso requiere una conexión con Supabase.";
  const { error } = await db.auth.signInWithPassword({ email: email.trim(), password });
  if (error) return "No pudimos iniciar sesión. Revisa tus datos e inténtalo de nuevo.";
  redirect("/");
}

export async function signOut() {
  const db = await createSessionClient();
  if (db) await db.auth.signOut({ scope: "local" });
  redirect("/acceso");
}
