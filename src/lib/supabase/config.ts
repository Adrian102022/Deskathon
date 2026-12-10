import "server-only";

export function supabaseConfig() {
  const url = process.env.SUPABASE_URL?.trim();
  const publishableKey = process.env.SUPABASE_PUBLISHABLE_KEY?.trim();
  const secretKey = process.env.SUPABASE_SECRET_KEY?.trim();

  if (!url && !publishableKey && !secretKey) return null;
  if (!url || !publishableKey || !secretKey) {
    throw new Error("Configura las tres variables de Supabase para habilitar la persistencia.");
  }

  return { url, publishableKey, secretKey };
}
