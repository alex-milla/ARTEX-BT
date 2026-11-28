# Checkpoint — Integración con `alex-milla/ARTEX-BT` (Fase 1, backend)

**Fecha:** 2026-11-28
**Rama:** `integrate/upstream-b8cd251`
**Fork de referencia:** `alex-milla/ARTEX-BT@main` → `b8cd251` (padre `BaaRai/ARTEX`)
**Ámbito:** traer el código base nuevo del fork sin perder los cambios locales de
**Reports** (fases 1-4) y **System Update** (fases 1-3).

## Qué se ha hecho

1. Se guardó un parche con todos nuestros cambios (`git diff --binary 3d8193a..HEAD -- artex/`).
2. Se descargó el ZIP del fork con el token de `env/.env` y se copió su contenido
   sobre `J:\ARTEX-main\artex\` (121 ficheros nuevos, 151 modificados, 0 borrados).
3. Se creó el commit de sincronización `4e77665 Sync source with alex-milla/ARTEX-BT b8cd251`.
4. Se reaplicó nuestro parche con `git apply --3way` y se resolvieron los 8
   conflictos a mano, conservando **las mejoras nuevas del fork** y **nuestras
   funciones**.

## Conflictos resueltos

| Fichero | Resolución |
| --- | --- |
| `agent/chat.go` | Se conserva `assembleChatTools` del fork y se añade `AgentKey: agentKey` a nuestro `RunInfo`. |
| `agent/mainagent.go` | Se conserva el toolset de orquestación sin DefaultTools del fork y se añade `AgentKey: "mainagent"`. |
| `agent/worker.go` | Se conservan los hooks `GateConstant` del fork y se añade `AgentKey: name`. |
| `db/migrate_test.go` | Se conserva nuestra versión que deriva la lista de migraciones con `loadMigrations` (ya no hardcodea 1..17). |
| `web/.../function/workspace/page.tsx` | Se conservan los imports nuevos `formatBytes` / `formatShortDateTime` del fork y nuestro botón **Send to Reports** y vista previa Markdown. |
| `web/src/i18n/locales/tr.json`, `zh-CN.json` | Se conservan **ambos bloques** de claves y se corrigió la coma entre ellos. `npm run test:i18n` pasa. |
| `web/src/lib/api.ts` | Se conservan **ambos bloques** de métodos: `chatBridge*` del fork y `reports*` / `update*` nuestros. |

## Decisiones adicionales

- **Renumberación de migración**: nuestra `0015_reports.sql` pasó a ser
  `0018_reports.sql`, porque el fork ya usa `0015_chat_bridges.sql`,
  `0016_chat_bridge_access.sql` y `0017_legacy_fact_capture_provenance.sql`.
  La cadena queda `0001..0018` sin huecos ni choques de checksum.
- **Schema SQL**: el `db/schema.sql` del fork no tenía la tabla `reports`
  (nuestro cambio estaba en el commit base original, no en el parche); se ha
  vuelto a añadir la sección *Reports / deliverables* con el mismo DDL.
- **Repo por defecto del actualizador**: `alex-milla/ARTEX-BT` en
  `server/updater_api.go`, `server/update_check.go` y `update-lxc.sh`.
- Se descartaron las bases de datos de prueba del PostgreSQL portátil
  (`artex_server`, `artex_db`, etc.) porque tenían registrada la migración
  `0015_reports.sql` con el nombre antiguo.

## Validación de la Fase 1

- `go build ./...` → **OK** (baja y compila Norma `v0.4.12` del fork).
- `go vet ./...` → **OK**.
- `go test ./db/...` con PostgreSQL real → **OK** (incluye migraciones `0001..0018`,
  secretos y CRUD de informes).
- Tests focalizados de `server` (reports + publisher + updater + backups) →
  **OK** en dos ejecuciones consecutivas.
- `npm run test:i18n` → **OK** (ambos diccionarios fusionados).

La suite completa de `server` muestra 23 fallos que son los mismos problemas
preexistentes de Windows del fork original (PowerShell `&&`, Python ausente,
permisos para symlinks, limpieza `TempDir` y temporizaciones de los nuevos tests
`antipoll`/`sweep`), **ninguno relacionado con Reports ni con System Update**.

## Pendiente (Fase 2)

- Fusionar y validar el frontend completo: páginas nuevas del fork
  (`function/browser`, `system/chat-bridge`) junto a las nuestras
  (`function/reports`, `system/update`).
- Pasar `npx tsc --noEmit`, `npx biome check` y `NEXT_EXPORT=1 npm run build`.
- Revisar que las nuevas features del fork (Shared Browser, Chat Bridge,
  Knowledge Pack, ledgers, etc.) queden accesibles desde el menú y sus rutas.
- **El update del LXC sigue en stand-by**: no se ha compilado ni copiado nada a
  `/opt/artex-en`. El token de `env/.env` está ignorado por Git; no subirlo.

## Seguridad

El token usado para consultar GitHub está en `env/.env`, fuera del repository
(ignorado en `.gitignore`). No se ha copiado a ningún fichero versionado ni a
los mensajes de commit.
