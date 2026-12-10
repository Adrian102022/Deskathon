export class BackendError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = "BackendError";
    this.status = status;
  }
}

export function requireUuid(value: unknown): string {
  if (typeof value !== "string" || !/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(value)) {
    throw new BackendError("El identificador no es válido.", 400);
  }
  return value.toLowerCase();
}

export function readResult<T>(result: { data: T; error: unknown }): T {
  if (result.error) throw new BackendError("No se pudo recuperar el expediente. Intenta de nuevo.", 503);
  return result.data;
}
