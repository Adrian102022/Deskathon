import type { Metadata } from "next";
import { redirect } from "next/navigation";
import { AssistantMark } from "@/components/assistant-mark";
import { supabaseConfig } from "@/lib/supabase/config";
import { getSession } from "@/lib/supabase/session";
import { AccessForm } from "./access-form";

export const metadata: Metadata = { title: "Acceso | ExpedIA" };

export default async function AccessPage() {
  if (!supabaseConfig() || (await getSession())) redirect("/");

  return (
    <div className="mx-auto flex w-full max-w-md flex-1 flex-col justify-center px-4 py-10 sm:py-16">
      <div className="space-y-6">
        <header className="space-y-3">
          <AssistantMark size={42} active />
          <div className="space-y-1.5">
            <h1>Accede a tus expedientes</h1>
            <p className="text-sm text-muted sm:text-base">
              Usa el correo y la contraseña de tu cuenta de ExpedIA para consultar tus trámites privados.
            </p>
          </div>
        </header>
        <AccessForm />
      </div>
    </div>
  );
}
