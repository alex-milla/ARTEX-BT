# Estado del proyecto ARTEX — rama `feature/report-deliverables`

Objetivo: los informes técnicos/ejecutivos generados por los agentes deben publicarse
en una sección propia de la GUI (con renderizado Markdown) en lugar de quedar como
archivos sueltos en `<data>/sessions/conv-<id>`. Todo el código y los mensajes de
producto se escriben en inglés; la conversación con el operador es en español.

## Rama y ubicación

- Repositorio Git inicializado en `J:\ARTEX-main` (antes no tenía `.git`).
- Rama de trabajo: `feature/report-deliverables`.
- Proyecto real: `J:\ARTEX-main\artex` (Go + Next.js).
- `.tools/` contiene un toolchain de Go 1.26.11 y un PostgreSQL 16 portátiles,
  descargados **dentro** del directorio de trabajo solo para validación; están
  excluidos con `.gitignore` y no forman parte del producto.

## Arquitectura de la solución (4 fases)

1. **Fase 1 — BD y persistencia** (esta fase): tabla `reports`, migración `0015`,
   modelo y CRUD en Go. ✅ Implementada y validada.
2. **Fase 2 — Agente/herramienta** ✅ Implementada y validada: host tools
   `publish_report` / `list_reports`, regla fija en los tres *system prompts*
   (`chatWorkDirSpec`, `artifactSpec`, `workerArtifactSpec`) y atribución
   automática vía `RunInfo.AgentKey` + `SessionID = conv-<id>`.
3. **Fase 3 — API HTTP** ✅ Implementada y validada: rutas `/api/reports`
   (list/get/create/patch/delete/download) y `/api/reports/import-workspace`
   para rescatar `.md` ya existentes en `sessions/conv-31`. Todas tras `requireAuth`.
4. **Fase 4 — GUI** ✅ Implementada y validada: entrada "Reports" en el menú,
   página `/function/reports` con filtros, visor Markdown, copiar/descargar/
   imprimir/editar, y botón "Send to Reports" en Workspace. Diccionarios i18n
   actualizados (TR y ZH-CN).

## Fase 1 — ficheros tocados

| Fichero | Acción |
| --- | --- |
| `artex/db/migrations/0015_reports.sql` | creado: DDL idempotente de `reports` + índices + trigger `updated_at`. |
| `artex/db/schema.sql` | sección N añadida al final con el mismo DDL (para BDs nuevas). |
| `artex/db/reports.go` | creado: modelo `Report`, `ReportInput/Patch/Filter`, validación sin SQL, CRUD (`Create/Get/List/Count/Update/Delete`). |
| `artex/db/reports_test.go` | creado: tests puros de validación + test CRUD con PostgreSQL (se salta si no hay DSN). |
| `.gitignore` | creado: excluye `.tools/`. |

### Decisiones de diseño

- `task_id` / `conversation_id` **sin foreign keys**: un entregable es historial
  del operador y debe sobrevivir al borrado de la tarea o del chat (misma
  convención que `findings` y los ledgers de uso).
- `kind` validado por whitelist en Go (`general|executive|technical|remediation`),
  sin CHECK en SQL, igual que `findings.status`: añadir un tipo no requiere migración.
- `file_path` (copia limpia en `<data>/reports`) y `source_path` (origen importado,
  p. ej. `sessions/conv-31/foo.md`) son rutas **relativas** normalizadas; se
  rechazan absolutas y `..`.
- `content` se guarda byte-a-byte (no se recorta) con límite de 4 MiB; `title`,
  `target`, `summary` y `agent_key` se normalizan y acotan.
- La migración y `schema.sql` contienen DDL idéntico e idempotente: en BDs
  existentes `schema.sql` corre primero y la migración queda como no-op
  registrada; en BDs nuevas ambos son seguros.

## Fase 2 — ficheros tocados

| Fichero | Acción |
| --- | --- |
| `artex/agent/runinfo.go` | `RunInfo` gana `AgentKey`; se rellena en chat/worker/mainagent/planner. |
| `artex/agent/report_rule.go` | creado: regla de código (no editable en BD) que exige publicar los informes con `publish_report`. |
| `artex/agent/chat.go`, `worker.go`, `mainagent.go`, `planner.go` | añaden `AgentKey` al `RunInfo` y la regla a las colas de prompt. |
| `artex/server/report_tools.go` | creado: `publish_report` (crear/actualizar, copia `.md` limpia en `<data>/reports`), `list_reports`, atribución desde el contexto y slug seguro. |
| `artex/server/orchestration.go` | `hostTools()` registra las dos herramientas nuevas. |
| `artex/agent/report_rule_test.go`, `artex/server/report_tools_test.go` | tests nuevos (regla inamovible, slug, atribución, publicar/listar/actualizar con PG real y disponibilidad para agentes sin binding). |

### Decisión de diseño de la Fase 2

`publish_report` / `list_reports` **no se siembran en la tabla `tools`**: las
host tools sin fila pasan `ToolResolve` para todos los agentes, incluidos los
personalizados que el usuario cree más adelante. Así la regla del prompt siempre
tiene una herramienta detrás y no puede desactivarse por accidente quitando un
binding. Si se quiere un interruptor global, se añadirá en una fase posterior.

## Fase 3 — ficheros tocados

| Fichero | Acción |
| --- | --- |
| `artex/server/reports.go` | creado: 7 handlers REST, DTO de lista sin `content`, paginación/filtros, descarga `.md` e importación desde Workspace con el mismo confinamiento que el gestor de archivos. |
| `artex/server/server.go` | registro de las rutas `/api/reports...` en `Handler()`. |
| `artex/server/reports_api_test.go` | creado: test HTTP integral con JWT (401 sin token, crear/listar/detalle/parchear/descargar/importar/eliminar y rechazo de rutas que escapan). |

## Nota de navegación de ficheros grandes (Fase 4)

- `artex/web/src/lib/api.ts` (1520 líneas): helpers `http/get/post/patch/del`
  (~127-178, 235-242); método `report` de `/api/report` (~1064); gestor de
  Workspace (~498-538). La Fase 4 añade un bloque de `published reports` junto
  al método `report`.
- `artex/web/src/lib/types.ts` (1874 líneas): tipos de Workspace en ~336-353;
  los tipos `Report*` se añaden justo después.
- `artex/web/src/i18n/locales/{tr,zh-CN}.json` (2728 líneas cada uno):
  diccionarios planos con paridad exacta de claves; `scripts/check-i18n.mjs`
  exige que toda clave literal `t("...")` exista en ambos con los mismos
  placeholders. Las claves nuevas se añaden al final de cada diccionario.

## Fase 4 — ficheros tocados

| Fichero | Acción |
| --- | --- |
| `artex/web/src/app/(main)/function/reports/page.tsx` | creado: lista filtrable con paginación, visor Markdown, vista raw, edición, copiar, descargar, imprimir, borrar y diálogo de importación desde Workspace. |
| `artex/web/src/app/(main)/function/workspace/page.tsx` | vista previa Markdown para `.md` y botón **Send to Reports**. |
| `artex/web/src/lib/types.ts` | tipos `ReportKind`, `ReportItem`, `Report`, `ReportList`. |
| `artex/web/src/lib/api.ts` | métodos `reports`, `reportDoc`, `createReportDoc`, `updateReportDoc`, `deleteReportDoc`, `importWorkspaceReport`, `downloadReportDoc`. |
| `artex/web/src/navigation/sidebar/sidebar-items.ts` | entrada **Reports** (`/function/reports`, icono `FileText`). |
| `artex/web/src/i18n/locales/{tr,zh-CN}.json` | 27 claves nuevas con paridad de placeholders. |

## Validación Fase 1

- `gofmt` aplicado a los dos ficheros Go nuevos.
- `go build ./...` → OK.
- `go vet ./db/...` → OK.
- `go test ./db/... -run TestReport -v` → 3 tests puros PASS; `TestReportCRUD`
  SKIP cuando no hay DSN.
- Con PostgreSQL 16 portátil en `127.0.0.1:55432`:
  - `go test ./db/... -count=1` → **OK** (toda la suite, 88 s), incluido
    `TestReportCRUD` con BD real.
  - Se corrigió `db/migrate_test.go`: el helper `assertEmbeddedApplied` tenía
    hardcoded "versiones 1..14"; ahora deriva la lista de `loadMigrations()`,
    así que añadir la migración 0015 no rompe los tests y la comprobación de
    checksums sigue siendo igual de estricta.

## Validación Fase 2

- `gofmt` en todos los ficheros Go tocados; `go build ./...` → OK;
  `go vet ./agent/... ./server/...` → OK.
- Tests nuevos con PostgreSQL real → todos PASS
  (`TestReportRule*`, `TestPublishReportTool`, `TestReportSlug`,
  `TestReportScopeFromRunInfo`).
- Comparación con un worktree del commit base (`3d8193a`, en `.tools/baseline`):
  los fallos de las suites completas de `agent` y `server` en Windows son
  **idénticos** a los del código original (limpieza de `TempDir` con
  `traffic/_index` no vacío y pruebas de privilegios/rutas de Linux). Ningún
  fallo nuevo atribuible a esta fase.

## Validación Fase 3

- `gofmt`, `go build ./...` y `go vet ./server/...` → OK.
- `go test ./server/... -run '^TestReportsAPI$' -count=1 -v` con PostgreSQL real
  → **PASS** (incluye autenticación, importación desde `sessions/conv-31` y
  descarga del Markdown).
- Suite completa de `server` comparada con el commit base: mismos fallos
  preexistentes de Windows (`&&` en PowerShell, falta de Python, permisos en
  `evidence/blobs`, separadores de ruta y limpieza de `TempDir`); ningún fallo
  nuevo relacionado con informes.

## Validación Fase 4

- `npm ci` en `artex/web` (dependencias dentro del directorio de trabajo).
- `npm run test:i18n` → **OK** (2684 claves literales comprobadas en TR y ZH-CN).
- `npx tsc --noEmit` → **OK**.
- `npx biome check` sobre los 7 ficheros tocados → **OK** (solo avisos
  preexistentes de `noExplicitAny`/`noDocumentCookie` en tipos/cliente).
- `NEXT_EXPORT=1 npm run build` → **OK**; la ruta `/function/reports` aparece
  en el listado de páginas exportadas.

## Mejora posterior — autodetección de sesión al importar

Motivo: un informe antiguo guardado en `sessions/conv-31/` no estaba siendo
atribuido a la conversación 31 al importarlo desde Workspace (la herramienta
`publish_report` sí lo hacía, pero la importación no).

| Fichero | Acción |
| --- | --- |
| `artex/server/reports.go` | `reportScopeFromWorkspacePath` extrae `conversation_id` de `sessions/conv-<N>/...` y `task_id` de `tasks/<N>/...`; la importación rellena esos campos y el `agent_key` consultando la conversación en BD. Nuevo endpoint `GET /api/reports/importable` que lista `.md` de `sessions/` y `tasks/` con su origen detectado y si ya fueron importados. |
| `artex/db/reports.go` | `ReportExistsBySourcePath` para marcar archivos ya importados. |
| `artex/server/server.go` | ruta `/api/reports/importable`. |
| `artex/web/src/app/(main)/function/reports/page.tsx` | el diálogo de importación muestra los `.md` encontrados (con `conv-N` / `task-N` y badge *Imported*); al pulsar uno rellena la ruta. |
| `artex/web/src/lib/api.ts`, `types.ts` | método `importableReports` y tipo `ImportableReportFile`. |
| `artex/web/src/i18n/locales/{tr,zh-CN}.json` | 3 claves nuevas. |

### Validación de la mejora

- `go build ./...` + `go vet ./db/... ./server/...` → OK.
- `go test ./db/... -run '^TestReportCRUD$'` con PG real → PASS (nueva
  comprobación de `ReportExistsBySourcePath`).
- `go test ./server/... -run '^Test(ReportScopeFromWorkspacePath|ReportsAPI|PublishReportTool)$'`
  con PG real → PASS: importación desde `sessions/conv-<id>` recupera
  `conversation_id` y `agent_key`; importación desde `tasks/777/...` recupera
  `task_id`; el endpoint `importable` lista el archivo y lo marca importado.
- Suite completa de `server`: mismos fallos preexistentes de Windows
  (`TempDir`, PowerShell `&&`, Python ausente, permisos) que en el commit base;
  ningún fallo relacionado con informes.
- `npm run test:i18n`, `npx tsc --noEmit`, `npx biome check` y
  `NEXT_EXPORT=1 npm run build` → OK.

## Sistema de actualizaciones desde GitHub — Fase 1 (núcleo Go)

Patrón del operador (`md/sistema-actualizaciones-github.md`, proyecto M4-CMS)
portado a **Go puro**, sin PHP ni dependencias externas. Fases previstas: 1
núcleo, 2 endpoints REST, 3 GUI + script de arranque en el LXC.

| Fichero | Acción |
| --- | --- |
| `artex/server/updater_manifest.go` | creado: `UpdateManifest` SHA-256 (`data` equivalent: `.update_manifest.json`), `updatePathAllowed` (solo `VERSION` y `skills/`; nunca `config.json`, `.env`, `keys/`, `data/`, binario), `syncUpdateTree` (copiados/omitidos/borrados, no borra edits del operador), extracción ZIP anti zip-slip/symlink/límites, `SHA256SUMS`, backups `backup_YYYYMMDD_HHMMSS` con rotación a 15 y restore con pre-backup. |
| `artex/server/updater.go` | creado: `UpdateManager` (config repo/branch/mode/token), cliente GitHub (`releases/latest` + fallback a `tags`), selección de asset por GOOS/GOARCH, verificación de checksum, smoke test del binario, swap atómico, instalación por release o por rama (build local con `build.sh`), restore y estado de job con logs. |
| `artex/server/updater_manifest_test.go`, `artex/server/updater_test.go` | creados: tests de manifiesto/sync, zip-slip, checksum, backup/restore, normalización de config, GitHub con `httptest`, install + restore de binario. |

Notas de diseño: backups y manifiesto viven en `<installDir>/.update/` (fuera
del `data/` que navega Workspace). El token nunca se devuelve en `Status()`.
Los seams (`githubAPIBase`, `assertUpdateURL`, `downloadUpdateFile`,
`runUpdateSmokeTest`, `runUpdateSourceBuild`) permiten testear sin red real.

### Validación Fase 1

- `gofmt`, `go build ./...`, `go vet ./server/...` → OK.
- `go test ./server/... -run 'TestUpdate|TestManifest|TestExtractRelease|TestVerifyRelease|TestBackupAndRestore...'` → **OK** (12 tests nuevos).
- Suite completa de `server` → solo los 2 fallos preexistentes de Windows
  (`TestExecPython` sin Python, `TestSkillRelPath` con `\`), ninguno nuevo.

### Fase 2 — API REST y configuración

| Fichero | Acción |
| --- | --- |
| `artex/server/updater_api.go` | creado: 5 handlers (`GET status`, `PUT config`, `POST check/install/restore`) tras JWT; configuración persistida en `settings`; token cifrado y nunca devuelto (`token_configured`); `installRoot()` desde el ejecutable o `ARTEX_INSTALL_DIR`; autodetección del repo desde `.git/config`. |
| `artex/server/server.go` | campo `updates *UpdateManager`, inicialización en `New()` y registro de las rutas `/api/system/update/*`. |
| `artex/server/update_check.go` | el banner de nueva versión usa ahora el repo configurado (env > BD > `git remote`), no el repo fijo; `reset()` al cambiar de repo. |
| `artex/db/secrets.go` | `update_github_token` añadido a `secretSettingKeys` (AES-256-GCM). |
| `artex/db/secrets_test.go` | fixture ampliada con la nueva clave (paridad de secretos cifrados). |
| `artex/server/updater_api_test.go` | tests HTTP: 401 sin token, config válida/inválida, token cifrado en BD y nunca en la respuesta, clear token, check/install/restore por HTTP. |

### Validación Fase 2

- `gofmt`, `go build ./...`, `go vet ./db/... ./server/...` → OK.
- `go test ./db/...` con PostgreSQL real → **OK** (se corrigió la fixture de
  secretos para la nueva clave).
- `go test ./server/... -run 'TestDetectGitHubRepoFromGit|TestUpdateRESTAPI'`
  con PG real → **OK**.
- Suite completa de `server` → los mismos fallos preexistentes de Windows
  (`TempDir traffic/_index`, Python ausente, separadores), ninguno del updater.

### Fase 3 — GUI y arranque en el LXC

| Fichero | Acción |
| --- | --- |
| `artex/web/src/app/(main)/system/update/page.tsx` | creado: configuración del repo/rama/modo/token, estado de versión, notas de release, consola de progreso con polling, botones Check/Install/Force Reinstall y tabla de backups con Restore. Recarga sola cuando `/api/health` responde con la nueva versión. |
| `artex/web/src/lib/types.ts`, `api.ts` | tipos `UpdateStatus/Config/Job/Backup` y 5 métodos de API. |
| `artex/web/src/navigation/sidebar/sidebar-items.ts` | entrada **System Update** bajo System. |
| `artex/web/src/i18n/locales/{tr,zh-CN}.json` | 35 claves nuevas con paridad de placeholders. |
| `artex/server/updater.go` | hook de reinicio opcional `ARTEX_UPDATE_RESTART_CMD` (detached tras 1 s) tras install/restore. |
| `artex/update-lxc.sh` | creado: primera actualización manual en el LXC (backup, release/branch, SHA256SUMS, anti zip-slip, smoke test, swap atómico, remote Git y drop-in systemd para reinicios por GUI). |
| `artex/docs/system-update.md` | creado: procedimiento y referencia de API. |

### Validación Fase 3

- Go: `gofmt`, `go build ./...`, `go vet ./server/...` → OK; tests del
  actualizador con PostgreSQL real → OK.
- `bash -n artex/update-lxc.sh` → OK (Git bash).
- Frontend: `npm run test:i18n`, `npx tsc --noEmit`, `npx biome check` y
  `NEXT_EXPORT=1 npm run build` → OK; `/system/update` aparece en la exportación.

## Integración con `alex-milla/ARTEX-BT` (Fase 1 completada)

Se ha sincronizado el código base con el fork `alex-milla/ARTEX-BT@b8cd251`
en la rama `integrate/upstream-b8cd251` y se han reaplicado todos nuestros
cambios (Reports + System Update) resolviendo 8 conflictos a mano. Detalle
completo en `md/checkpoint-2026-11-28-integracion-artex-bt.md`.

- Nuestra migración pasa a `0018_reports.sql` (el fork ocupa 0015-0017).
- `db/schema.sql` vuelve a incluir la tabla `reports`.
- Repo por defecto del actualizador: `alex-milla/ARTEX-BT`.
- Validación: `go build ./...`, `go vet ./...`, tests de `db` y focalizados de
  `server`, y `npm run test:i18n` → OK.

### Integración Fase 2 completada (frontend)

Validado el frontend fusionado: `tsc --noEmit`, `biome check` sobre nuestros
8 ficheros, `npm run test:i18n` y `NEXT_EXPORT=1 npm run build` → todo OK. La
exportación incluye `/function/browser`, `/function/reports`,
`/system/chat-bridge` y `/system/update`. Detalle en
`md/checkpoint-2026-11-28-integracion-artex-bt-fase2.md`.

## Release `v0.0.1-BT` publicada

Subida a `alex-milla/ARTEX-BT` en la rama `release/v0.0.1-BT` (commit
`05d7663`, sin tocar `main`), tag anotado `v0.0.1-BT` y Release pública con
los ZIPs linux/windows y `SHA256SUMS`. Detalle y hashes en
`md/checkpoint-2026-11-28-release-v0.0.1-BT.md`.

## Release `v0.0.2-BT` publicada

Estructura definitiva: `README.md` en la raíz, código en `build/`. Eliminadas
todas las referencias a LXC y el idioma turco. Tag `v0.0.2-BT`, Release pública
con ZIPs linux/windows y `SHA256SUMS`. Detalle en
`md/checkpoint-2026-11-28-release-v0.0.2-BT.md`.

El código está ahora en `main` (`6c0169d`); se eliminaron las ramas
`release/v0.0.1-BT` y `release/v0.0.2-BT`, la release antigua `v0.0.1-BT` y su
tag. En GitHub solo quedan la rama `main`, el tag `v0.0.2-BT` y una release.

## Pendiente

- El **update del servidor sigue en stand-by**: no se ha ejecutado
  `bootstrap-update.sh` ni copiado nada a `/opt/artex-en`. Posibles mejoras
  futuras no solicitadas: interruptor global para las tools de informes,
  firma/PDF y exportación por empresa.
