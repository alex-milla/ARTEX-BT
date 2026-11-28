# Checkpoint — Subida a GitHub y Release `v0.0.1-BT`

**Fecha:** 2026-11-28
**Repositorio:** `alex-milla/ARTEX-BT` (fork de `BaaRai/ARTEX`)
**Release:** https://github.com/alex-milla/ARTEX-BT/releases/tag/v0.0.1-BT

## Qué se ha hecho

1. Se creó la rama local `release/v0.0.1-BT` desde el `main` remoto (`b8cd251`)
   y se aplicó encima el árbol integrado de `integrate/upstream-b8cd251`
   (Reports + System Update sobre el fork). **No se ha sobrescrito `main`**.
2. Se añadieron `VERSION` (`0.0.1-BT`) y la sección `[0.0.1-BT]` en
   `CHANGELOG.md` (en inglés, formato Keep a Changelog que usa el workflow).
3. Commit de release: `05d7663 Release v0.0.1-BT: Reports and System Update on upstream b8cd251`.
4. Tag anotado `v0.0.1-BT` y push de la rama y del tag a GitHub con el token
   de `env/.env` (el token **no** quedó guardado en `.git/config`).
5. Compilación local de los binarios con Go 1.26.11 y frontend embebido
   (`-tags embedui`, `-X main.version=0.0.1-BT`) para linux/amd64 y windows/amd64.
6. Creación de la Release `v0.0.1-BT` con título, notas del CHANGELOG y los
   3 assets publicados.

## Estado remoto verificado

| Elemento | Valor |
| --- | --- |
| Rama remota | `release/v0.0.1-BT` → `05d7663044614ef805bdb554a41bcacf811ace41` |
| Tag | `v0.0.1-BT` (anotado) |
| Release | `v0.0.1-BT` · `https://github.com/alex-milla/ARTEX-BT/releases/tag/v0.0.1-BT` |
| Assets | `artex-0.0.1-BT-linux-amd64.zip`, `artex-0.0.1-BT-windows-amd64.zip`, `SHA256SUMS` |

### SHA-256 de los assets

```
340cc3affd9aee6f151ba2e180700a44fbdc7b9dd1a01777ee29b422315c1612  artex-0.0.1-BT-linux-amd64.zip
e669ac3d573233d22b95a58b656f4dae0918e2367ca461f289c16c0fb2ca7064  artex-0.0.1-BT-windows-amd64.zip
```

Cada ZIP contiene el binario `artex` (o `artex.exe`), `start.sh`/`start.bat`,
`update-lxc.sh` (solo Linux), `skills/`, `config.example.json`, `README.md` y
`VERSION`, con la misma estructura que genera `build.sh`.

## Notas

- El workflow `.github/workflows/release.yml` no ha generado ejecuciones en este
  fork, por lo que los assets publicados son los compilados localmente; la
  ReleaseAPI devuelve exactamente los 3 ficheros anteriores.
- El token de `env/.env` sigue ignorado por Git; no se ha subido ni aparece en
  commits, tags ni notas de release.
- `main` del fork permanece en `b8cd251`; la nueva rama permite abrir un PR si
  se quiere integrar el trabajo en la línea principal.

## Pendiente

- El update del LXC sigue en **stand-by**: no se ha ejecutado `update-lxc.sh`
  ni copiado nada a `/opt/artex-en`.
