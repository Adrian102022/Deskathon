import type { Metadata } from "next";
import type { ReactNode } from "react";
import { connection } from "next/server";
import { AppShell } from "@/components/app-shell";
import { product } from "@/config/product";
import { supabaseConfig } from "@/lib/supabase/config";
import "@fontsource-variable/instrument-sans";
import "@fontsource-variable/red-hat-text";
import "@fontsource-variable/red-hat-mono";
import "./globals.css";

export const metadata: Metadata = {
  title: product.name,
  description: product.description,
};

export default async function RootLayout({ children }: Readonly<{ children: ReactNode }>) {
  await connection();
  return (
    <html lang={product.locale}>
      <body>
        <AppShell demo={!supabaseConfig()}>{children}</AppShell>
      </body>
    </html>
  );
}
