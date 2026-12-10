"use client";

import { useActionState } from "react";
import { signIn } from "./actions";

export function AccessForm() {
  const [error, action, pending] = useActionState(signIn, null);

  return (
    <form action={action} className="panel space-y-4">
      <div>
        <label htmlFor="email" className="mb-1.5 block text-sm font-semibold text-ink">
          Correo
        </label>
        <input
          id="email"
          name="email"
          type="email"
          required
          maxLength={254}
          autoComplete="username"
          placeholder="tu@correo.com"
          className="control"
        />
      </div>
      <div>
        <label htmlFor="password" className="mb-1.5 block text-sm font-semibold text-ink">
          Contraseña
        </label>
        <input
          id="password"
          name="password"
          type="password"
          required
          maxLength={1024}
          autoComplete="current-password"
          className="control"
        />
      </div>
      {error && (
        <p role="alert" className="save-feedback rounded-xl border border-error/25 bg-error-soft p-3 text-sm text-error">
          {error}
        </p>
      )}
      <button className="button button-primary w-full" type="submit" disabled={pending}>
        {pending ? "Ingresando…" : "Iniciar sesión"}
      </button>
    </form>
  );
}
