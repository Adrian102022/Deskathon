import "server-only";

import { createClient } from "@supabase/supabase-js";
import { supabaseConfig } from "./config";

export function createAdminClient() {
  const config = supabaseConfig();
  if (!config) throw new Error("La persistencia de Supabase no está configurada.");
  return createClient(config.url, config.secretKey, {
    auth: { persistSession: false, autoRefreshToken: false, detectSessionInUrl: false },
  });
}
