import type { Metadata } from "next";
import { redirect } from "next/navigation";
import { supabaseConfig } from "@/lib/supabase/config";
import { getSession } from "@/lib/supabase/session";
import { AccessForm } from "./access-form";

export const metadata: Metadata = { title: "Acceso | ExpedIA" };

export default async function AccessPage() {
  if (!supabaseConfig() || await getSession()) redirect("/");
  return (
    <div className="page-frame max-w-md space-y-5">
      <header className="space-y-2">
        <h1>Accede a tus expedientes</h1>
        <p className="text-muted">Usa el correo y la contraseña de tu cuenta de ExpedIA.</p>
      </header>
      <AccessForm />
    </div>
  );
}
