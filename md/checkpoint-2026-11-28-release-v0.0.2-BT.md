# Checkpoint — Release `v0.0.2-BT`

**Fecha:** 2026-11-28
**Rama:** `release/v0.0.2-BT`
**Tag:** `v0.0.2-BT`
**Release:** https://github.com/alex-milla/ARTEX-BT/releases/tag/v0.0.2-BT

## Cambios aplicados

1. **Estructura del repositorio**:
   - `.git` se movió a la raíz `J:\ARTEX-main`.
   - Todo el código fuente canónico (la copia con Reports + System Update) se
     promovió de `build/artex/` a `build/`, eliminando la copia duplicada del
     fork que había en la raíz de `build/`.
   - Se creó `README.md` en la raíz, con la misma estructura publicada en GitHub.
   - `env/` y `.tools/` siguen ignorados por Git; `build/dist` y
     `build/web/node_modules` también.
   - La raíz remota de la rama contiene exactamente: `.gitignore`, `README.md`,
     `build/` y `md/`.

2. **Sin referencias a LXC**:
   - `update-lxc.sh` → `bootstrap-update.sh`.
   - Comentarios, documentación y User-Agent actualizados
     (`artex-bootstrap-updater`), y entrada del CHANGELOG reescrita.

3. **Sin idioma turco**:
   - Eliminado `build/web/src/i18n/locales/tr.json`.
   - `index.ts` registra solo `en` y `zh-CN` (English por defecto).
   - Actualizados `i18n.test.mjs`, `i18n/README.md`, `sessions-tab.tsx`,
     `report/report_test.go` y la entrada histórica del CHANGELOG.
   - Los ZIPs y el código no contienen `tr.json`, `Türkçe`, `tr-TR` ni
     `update-lxc.sh`.

4. **Versión y changelog**: `build/VERSION` = `0.0.2-BT` y sección
   `[0.0.2-BT]` añadida al CHANGELOG.

## Validación

| Comando | Resultado |
| --- | --- |
| `go build ./...` (en `build/`) | OK |
| `go vet ./...` | OK |
| `go test ./report/...`, `./db/...` y tests focalizados de `./server/...` con PostgreSQL | OK |
| `npm run test:i18n` | OK (5 tests, solo en/zh-CN) |
| `npx tsc --noEmit` | OK |
| `npx biome check` en los ficheros tocados | OK |
| `NEXT_EXPORT=1 npm run build` | OK; `/function/reports` y `/system/update` presentes |
| Auditoría de secretos en ZIPs e historial Git | 0 hallazgos |

## Release publicada

| Asset | SHA-256 |
| --- | --- |
| `artex-0.0.2-BT-linux-amd64.zip` | `7779b5f80dadf5a0d9cb4932ce9fe03e4db2a00cd9d8a66d0a79a38a734988ee` |
| `artex-0.0.2-BT-windows-amd64.zip` | `9cf4f25cc4cfca9c008647cb76ccecbfdccfeb4de6cd8d6fea70532fcd07b9d5` |

`SHA256SUMS` publicado con ambos hashes. Cada ZIP incluye el binario con la GUI
embebida (`main.version=0.0.2-BT`), `start.sh`/`start.bat`,
`bootstrap-update.sh` (Linux), `skills/`, `config.example.json`, `README.md` y
`VERSION`.

## Seguridad

El token de `env/.env` se usó solo en memoria; no está en `.git/config`, en
ningún commit/tag, ni dentro de los ZIPs. Se verificó con `git log --all -S`
sobre el prefijo del token: 0 coincidencias.

## Pendiente

El update del servidor sigue en stand-by: no se ha ejecutado
`bootstrap-update.sh` ni copiado nada a `/opt/artex-en`.
