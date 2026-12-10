# Acceso a Supabase

`session.ts` crea un cliente por petición para las lecturas protegidas por RLS. `admin.ts` crea el cliente de escritura para servicios de servidor. Las escrituras iniciadas por una persona verifican su identidad y el expediente antes de usar ese cliente. Consulta el [README del proyecto](../../../README.md) para configurar ambos modos.
