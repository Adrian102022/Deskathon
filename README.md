# ExpedIA

Plataforma para administrar expedientes, documentos y decisiones de autorización. La interfaz de Stitch funciona en dos modalidades. Con Supabase, cada usuario autenticado consulta sus expedientes y guarda borradores y adjuntos. Con las variables de Supabase vacías se muestra el flujo de ejemplo.

## Instalación y ejecución

Requiere Node.js 24 o superior y npm. Las pruebas usan el ejecutor nativo de Node.js con TypeScript.

```sh
npm ci
npm run dev
```

Abre [ExpedIA en el entorno local](http://localhost:3000). Los datos de ejemplo son temporales. En la modalidad con Supabase las rutas de seguimiento utilizan el identificador del expediente, por ejemplo `/ejecucion?caso=<uuid>`.

```sh
npm run lint
npm run typecheck
npm test
npm run build
npm start
```

`typecheck` valida los contratos estáticos de `tests/contracts.types.ts`. `npm test` ejecuta las pruebas de estados, autorización y validación de archivos, y prueba las migraciones contra PostgreSQL embebido (PGlite) con roles y tablas mínimas de Auth y Storage. Estas pruebas no requieren Docker ni credenciales. Para usar `npm start`, detén primero el servidor de desarrollo si ocupa el mismo puerto.

## Configurar Supabase

Para desarrollo local, inicia Docker y ejecuta la CLI desde la raíz del proyecto.

```sh
npx --yes supabase@3.6.0 start
npx --yes supabase@3.6.0 status
```

La configuración local usa el puerto `55321` para la API y `55322` para PostgreSQL. Copia `.env.example` a `.env.local` y coloca en `SUPABASE_URL`, `SUPABASE_PUBLISHABLE_KEY` y `SUPABASE_SECRET_KEY` los valores de **API URL**, **Publishable** y **Secret**. Crea una cuenta con correo y contraseña en Authentication → Users (Studio local en el puerto `55323` si se inició Studio). Después inicia sesión en `/acceso`. Las tres variables las usa el servidor y la clave secreta debe permanecer fuera de cualquier variable con prefijo `NEXT_PUBLIC_`. Usa HTTPS para la aplicación fuera del entorno local.

Para un proyecto alojado, revisa las migraciones antes de aplicarlas por el flujo de migración de tu equipo. Configura los mismos tres valores con las claves del proyecto y habilita Email como proveedor de Auth. Verifica que `public` esté expuesto en Data API y mantén `expedia_private` fuera de los esquemas expuestos. El arranque de Next.js nunca aplica migraciones. [Claves de Supabase](https://supabase.com/docs/guides/getting-started/api-keys) · [Migraciones de base de datos](https://supabase.com/docs/guides/deployment/database-migrations)

### Migraciones

| Archivo | Contenido |
| --- | --- |
| `20261210200249_expedientes.sql` | Nueve tablas, estados, identificadores UUID, relaciones del mismo expediente, restricciones y orden de consulta. |
| `20261210200251_seguridad_expedientes.sql` | RLS, permisos, bucket privado y reglas transaccionales de estados, autorizaciones y bitácora. |
| `20261210210753_solicitudes_de_informacion.sql` | Solicitudes por expediente, borradores, entrega y registro de actividad. En local, aplica la nueva migración con `npx --yes supabase@3.6.0 migration up --local`. |

## Operación y seguridad

Las lecturas se ejecutan con la sesión del usuario. RLS limita el acceso al propietario en las tablas de expedientes y solicitudes y a los objetos con metadatos listos en el bucket privado `expedia-files`. Las escrituras de usuario pasan por servicios de servidor que verifican su sesión y el expediente. Los usuarios autenticados carecen de permisos directos de escritura en estas tablas y en ese bucket.

Para pedir información, un operador autorizado debe poner el expediente en `awaiting_input` mediante una transición válida y llamar del lado servidor a `request_case_information(case_id, pregunta, motivo, tipo)`, con `text` o `document` como tipo. La persona verá la solicitud en «Mis trámites». Puede guardar un borrador y retomarlo al entrar con la misma cuenta, o entregar la respuesta para que quede registrada. Una respuesta entregada no cambia por sí sola el estado del expediente. La bitácora conserva la referencia a la solicitud y el momento de la entrega. El contenido de la respuesta permanece en la solicitud.

Un comprobante listo con evidencia verificada se puede descargar aunque el trámite siga abierto. La pantalla muestra un cierre verificado cuando el expediente tiene estado `completed`, fecha de cierre y fuente de cierre verificada. Si existe un folio oficial, puede constar en el comprobante; la aplicación no genera uno.

Los adjuntos se validan en servidor por nombre, extensión, tipo declarado, firma y tamaño. Se guardan hasta 15 MB por archivo en PDF, JPG o PNG. El host y el proxy deben admitir ese tamaño. El servidor calcula la huella SHA-256. Reserva primero los metadatos, sube el objeto y lo hace visible solo cuando los metadatos quedan listos. Una falla de carga se compensa cuando es posible. Si Storage o PostgreSQL no están disponibles durante la limpieza, revisa las reservas antiguas en estado `pending` y los objetos huérfanos en una tarea operativa. La validación de tipo por firma no sustituye un análisis antimalware.

Cada autorización liga el propietario, la acción y su revisión. La acción conserva el destinatario y el alcance. Al cambiar el alcance, el trabajador debe cancelar la fila anterior y crear otra con una revisión sucesora y una nueva decisión. Registrar una autorización puede pasar el expediente a `approved`. El cierre requiere pasar por `verifying`, tener una fuente de cierre del mismo expediente con verificación registrada y concluir las tareas y acciones obligatorias.

Para una acción que vaya a pedir autorización, `external_actions.input` contiene exactamente `fields` y `attachments`. `fields` es un objeto de etiquetas comprensibles con valores de texto, número, booleano o nulo. `attachments` enumera las referencias `{ kind: "document" | "artifact", id: "<uuid>" }` a archivos listos del mismo expediente. Usa el objeto o la lista vacíos cuando no corresponda enviar nada de ese tipo. La pantalla y la acción de servidor bloquean la aprobación si falta esta revisión o alguno de sus archivos. El trabajador debe usar esos mismos datos y referencias al ejecutar, sin añadir parámetros que alteren el alcance autorizado.

## Siguiente fase

El trabajador de agentes deberá llamar los servicios de tareas y evidencia desde el servidor, solicitar la autorización cuando corresponda y reclamar la acción una sola vez con `claim_external_action` antes de invocar un adaptador. La futura verificación deberá cotejar la respuesta de origen, guardar la evidencia y resolver intentos de resultado incierto antes de reintentar. OpenRouter y los adaptadores externos están reservados para esa fase.

## Estructura

| Ruta | Responsabilidad |
| --- | --- |
| `src/app` | Rutas, estilos globales, metadatos y composición de la interfaz. |
| `src/components` | Componentes visuales reutilizables. |
| `src/features/cases` | Contrato del trámite, estados y puerto de consulta por propietario. |
| `src/features/agents` | Contratos de agentes y tareas, roles y herramientas permitidas. |
| `src/lib/ai` | Interfaz de proveedor de modelos. OpenRouter será un adaptador de servidor. |
| `src/lib/orchestrator` | Política de autorización del dominio para la futura coordinación de tareas. |
| `src/lib/execution` | Contratos para adaptadores de API, web y MCP. |
| `src/lib/documents` | Validación de archivos, almacenamiento privado e interfaces documentales. |
| `src/lib/supabase` | Clientes de sesión y de escritura, configuración y errores. |
| `src/types` | Exportaciones de los nueve contratos de dominio, con relaciones de evidencia. |
| `src/config` | Nombre, idioma y metadatos públicos. |
| `supabase/migrations` | Esquema de expedientes y seguridad de base de datos y Storage. |
| `tests` | Pruebas de ejecución y de compilación. |

## Diseño previsto

El **Planner** organiza la petición, el **Researcher** identifica requisitos y fuentes oficiales y el **Document Analyst** extrae datos de los documentos. El **Executor** usa herramientas autorizadas, el **Auditor** verifica resultados y el **Follow-up Agent** da seguimiento. Los roles siguen declarados como contratos TypeScript. El catálogo `CaseStatus` y el enum de PostgreSQL comparten los trece estados. Las transiciones se aplican en la base de datos y el diseño sigue en `src/app`, `src/components` y los tokens de Tailwind.
