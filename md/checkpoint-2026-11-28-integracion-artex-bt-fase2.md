# Checkpoint — Integración con `alex-milla/ARTEX-BT` (Fase 2, frontend)

**Fecha:** 2026-11-28
**Rama:** `integrate/upstream-b8cd251`
**Objetivo:** validar que la GUI del fork (nuevas páginas) convive con nuestras
páginas de **Reports** y **System Update** sin romper ninguna.

## Qué se ha hecho

1. `npx tsc --noEmit` sobre todo el frontend fusionado → sin errores.
2. `npx biome check --write` únicamente sobre los 8 ficheros que tocamos
   (`reports/page.tsx`, `workspace/page.tsx`, `system/update/page.tsx`,
   `api.ts`, `types.ts`, `sidebar-items.ts` y los dos diccionarios i18n) para
   adaptarlos al formatter/config del fork (clases Tailwind ordenadas e imports).
   **No se reformateó el resto del frontend del fork**: sus 216 avisos de
   `biome check` completos son preexistentes y no se tocaron.
3. Verificado el menú lateral con las 4 entradas resultantes:
   - Functions → **Browser** (fork), **Reports** (nuestro).
   - System → **Chat bot** (fork), **System Update** (nuestro).
4. `npm run test:i18n` → OK (diccionarios tr/zh-CN con las claves del fork y las
   nuestras, paridad de placeholders).
5. `NEXT_EXPORT=1 npm run build` → OK. La exportación estática incluye:
   `/function/browser`, `/function/reports`, `/system/chat-bridge` y
   `/system/update`.

## Validación de la Fase 2

| Comando | Resultado |
| --- | --- |
| `npx tsc --noEmit` | OK |
| `npx biome check` (8 ficheros tocados) | OK (solo avisos preexistentes `noExplicitAny` / `noDocumentCookie`) |
| `npm run test:i18n` | OK (5 tests) |
| `NEXT_EXPORT=1 npm run build` | OK (35 páginas, las 4 relevantes presentes) |

## Estado final de la integración

- Backend: Ver fase 1 del checkpoint `md/checkpoint-2026-11-28-integracion-artex-bt.md`
  (`go build`, `go vet`, tests de `db` y focalizados de `server` → OK).
- Frontend: esta fase → OK.
- Funciones nuevas del fork disponibles: Shared Browser, Chat Bridge (Telegram),
  Knowledge Pack, ledgers de explotación, leases, retarget/extend, etc.
- Funciones locales conservadas: Reports (publicación, importación desde
  `sessions/conv-*`, visor Markdown) y System Update (1 clic, backups, rollback).

## Pendiente

- **Nada de la integración**. Sigue en stand-by el update del LXC: no se ha
  compilado ni copiado ningún binario a `/opt/artex-en` ni ejecutado
  `update-lxc.sh`.
- El token de `env/.env` está ignorado por Git; no subirlo al repositorio.
