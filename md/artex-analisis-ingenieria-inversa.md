# Análisis de ingeniería inversa — ARTEX (`J:\ARTEX-main\artex`)

> **Versión 2** — resultado de tres pasadas de análisis (análisis inicial + re-análisis independiente con un segundo modelo + revisión adversarial de este documento con verificación en código de cada corrección).

**Objetivo:** entender qué es capaz de hacer la herramienta para derivar reglas de detección / analytics.
**Método:** análisis estático del código fuente (Go + Next.js + extensión Chrome + scripts), sin ejecutar nada. Todas las afirmaciones de riesgo verificadas contra el código.
**Volumen:** ~193.600 líneas de Go (~730 archivos), frontend Next.js (`web/`, export estático), extensión de navegador (`extension/`), 15 docs + 1 ejemplo en `docs/`.

---

## 1. Resumen ejecutivo — ¿qué es ARTEX?

ARTEX (repo upstream `github.com/BaaRai/ARTEX`, módulo Go `github.com/Autumn-27/artex` con `replace` a la librería de agente `github.com/BaaRai/Norma`) es una **plataforma autónoma de pentest offensivo dirigida por LLM**, self-hosted, AGPL-3.0. No es malware: es una herramienta ofensiva legítima, pero su comportamiento de host y de red es **indistinguible del de un atacante** si se despliega sin autorización, y concentra datos muy sensibles.

| Componente | Ubicación | Función |
|---|---|---|
| Binario servidor Go | `cmd/artex`, `server/` (~70.500 líneas) | API REST (~180 rutas) + UI embebida + orquestación |
| Motor de agentes LLM | `agent/` (140 archivos) | planner / worker / mainagent / goals / auto / pentest / retester / reporter / custom con herramientas reales |
| Proxy MITM de grabación | `traffic/` (54 archivos, `go-mitmproxy`) | Intercepta y graba **todo el tráfico HTTP del target en texto plano**; SOCKS5 (:1080) y transparent (:1081) opcionales |
| Extensión Chrome | `extension/` | Captura el tráfico de la pestaña activa vía `chrome.debugger` |
| Base de datos | `db/` (164 archivos) | PostgreSQL (datos, secretos cifrados, cuerpos LLM grabados, prompts editables) + SQLite sidecar de tráfico |
| Notificaciones | `notify/` | Webhook genérico + Telegram, DingTalk, Feishu, WeCom, email |
| Archivado | `archivestore/` | Paquetes de tareas a S3-compatible opcional |
| Skills | `skills/` (9 playbooks ofensivos) | Recon, API sec, codeaudit, patch-diff, bbot, playwright, RE, scopesentry, 3rd-party review |
| Arsenal Docker | `Dockerfile` | nuclei+templates, sqlmap, ffuf, dalfox, subfinder, httpx, katana, bbot, **nmap, hydra, john, hashcat, ncrack, impacket, scapy, netcat, sshpass, playwright/chromium** |

**Puertos** (`cmd/artex/main.go:101-103`): API/UI en `127.0.0.1:8787`, proxy MITM en `127.0.0.1:8788` (ambos configurables; `ARTEX_BIND_ADDR=0.0.0.0` expone). Opcionales: **SOCKS5 TCP+UDP en `127.0.0.1:1080`** (`ARTEX_SOCKS5_ENABLED`) y **proxy transparente IPv4 en `127.0.0.1:1081`** (`ARTEX_TRANSPARENT_TCP_ENABLED`). Escapes de aislamiento: `-dev-insecure-no-isolation`, `-exec-uid -1` (todo como root).

---

## 2. Arquitectura y procesos

```
Operador (navegador) ──HTTP 8787──► server (Go, corre como ROOT en Docker)
                                      ├── PostgreSQL (grafos, findings, secretos AEAD, llm_records,
                                      │                agent_prompts, intercept_rules, lessons, outbox)
                                      ├── SQLite sidecar (índice de tráfico) + blobs sha256 en data/traffic/
                                      ├── proxy MITM 8788 (CA propia en <data>/_ca/, captura en claro)
                                      │     ▲ + SOCKS5 :1080 (TCP+UDP) / transparent :1081 (opt-in)
        Extensión Chrome ──ingest──► traffic/external.go (mismo almacén que el proxy)
                                      │
        Agentes (Norma, PermissionMode=BYPASS en todos; prompts editables en BD)
                                      ├── Bash / shell_open (pty) — hijos uid 10001 vía shim bash→artex
                                      ├── file tools confinados (os.Root) al workdir
                                      ├── WebFetch (por el MITM, dialer pinned, redirects gateados)
                                      ├── custom tools: command | script(python) | http | shell
                                      ├── MCP stdio (exec como uid 10001) + MCP HTTP/SSE remoto
                                      ├── web_search (ddgs/brave/tavily/keenable/deepseek, OFF por defecto)
                                      └── scheduler + triggers: agentes que se autodisparan periódicamente
                                      │
        Salidas externas: LLM configurado, notify (webhook/Telegram/DingTalk/Feishu/WeCom/SMTP),
        S3 (archivado), backends de búsqueda, api.github.com (solo con ARTEX_UPDATE_CHECK=1)
```

- **Docker** (`Dockerfile`): servidor como **root** (sin `USER`); procesos del agente se bajan a uid/gid 10001 (`server/execpriv.go`). **Shadowing de bash**: `InstallBashShim` (`server/execpriv_unix.go:640-665`) crea un symlink llamado `bash` que apunta al propio binario `artex` y lo pone **primero en el PATH** (`ARTEX_EXEC_BASH` guarda el bash real); todo hijo `bash` se re-ejecuta como artex, aplica el drop y hace exec al bash real. Forensía: procesos `bash` cuyo exe es el binario `artex`.
- **Env sealing** (`server/envseal.go`, `cmd/artex/main.go`): al arrancar, re-ejecuta el proceso con un pipe heredado (`ARTEX_SEALED_FD`) para **borrar los secretos del bloque `/proc/<pid>/environ`**; `ScrubSecretEnv` limpia ~25 variables (DSN, API keys) del entorno Go. En plataformas sin soporte queda logueado.
- **Auth** (`server/auth.go`): usuario único `ARTEX`, bcrypt, JWT HS256 7 días con clave en `keys/jwt.key` (`ARTEX_JWT_KEY_DIR`, volumen `/app/keys`), setup-token one-time en logs al primer arranque, rate-limit de login que solo confía en `X-Forwarded-For` desde `ARTEX_TRUSTED_PROXIES`, cookie SameSite + check same-origin. Password versionado en caliente; `reset-password.sh` (115 líneas) resetea `auth.password_hash` vía psql local/docker con `--dsn`/`ARTEX_PG_DSN`.
- **Supevisores de arranque**: `start.sh` (Docker/ENTRYPOINT, relanza con backoff 1→60 s), **`start.bat` en Windows** (relanza `artex.exe` igual, usa `ping -n` como sleep), y unidad systemd de ejemplo (`docs/examples/artex.service`, usuario `artex`, `/opt/artex/artex`).

---

## 3. Capacidades detalladas por módulo

### 3.1 Servidor HTTP y API (`server/`, ~180 rutas en `server.go:771-1103`)
- UI Next.js 16 export estático embebida; cliente web **sin llamadas a APIs externas** (solo rewrites `/api`, telemetría Next desactivada en build, modo mock con `NEXT_PUBLIC_MOCK=1`).
- API: auth, companies/scope, tasks (CRUD, control por lotes, pausa, rerun de intents, LLM rotation `llm_rotate`), exploration (goals/intents/facts/findings/hints/constraints, bulk ops, lessons extract), assets, conversations/chat, intercept (aprobaciones pendientes/batch-decide/history, judge usage), custom tools, notify channels, llm profiles/test, mcp (CRUD + discover), skills (+upload), settings (noise), traffic (búsqueda, blobs, HAR import/export, replay, hooks tamper CRUD+dry-run+rollback), side-questions, stats, health/ready, target-gate exemptions, **workspace** (browse/edit/upload de archivos, confinado por `resolveWithinRoot`+`pathconfine.go`, subidas hasta 512 MiB), task archive (local/S3), task templates/categorías, posture/logs.
- **Custom tools** (`server/customtool.go`): 4 kinds — `command` (render→Bash, pasa por reglas argv), `script` (**solo Python**; temp `.py` en `workDir/.tools` o `ScriptDir` root-owned anti-symlink; params por stdin JSON + env `TOOL_*`; `exec.CommandContext`), `http` (URL renderizada pasa por el target gate si está activo + redirect hops gateados + egress governor; secretos en headers enmascarados con protección "destination changed"), `shell` (solo declaraciones de entorno).
- **Replay de tráfico** (`POST /api/traffic/replay`, `server/server.go:916`, `traffic/replay.go`): reenvía requests capturadas (posiblemente base64) con reescritura; header interno **`X-ARTEX-Replay-Nonce`**.
- **Sync ScopeSentry** (`server/sync_scopesentry.go`): cliente MCP-HTTP con `X-API-Key` que tira subdominios/apps/servicios (cap 5000/tipo) de una plataforma ASM externa al grafo de ARTEX.
- **Exec/aíslamiento** (`execpriv*.go`, `isolation_unix.go`, `execenv_unix.go`): drop a uid 10001 con `SysProcAttr.Credential` + shims; **self-test de aislamiento que intenta leer `/proc/<serverpid>/environ` y memoria para verificar que NO puede** (`isolation_unix.go:327+`); allowlist estricto de env para el executor; denegación de setuid en la imagen (`find / -xdev -perm /6000 -exec chmod a-s`) y `no-new-privileges`. `-exec-uid -1` o `-dev-insecure-no-isolation` desactivan todo; en no-unix el drop **falla cerrado** si se habilita.

### 3.2 Agentes LLM (`agent/`) — y su modelo de seguridad real
Roles built-in sembrados en BD (`db/db.go:254-281`): **goals, planner, mainagent, worker, auto, pentest**, más **retester** (re-explota findings cerrados de forma autónoma, `db/finding_retests.go`) y **reporter** (escribe reports con `update_finding_report/get_finding_traffic/bind_finding_traffic`) + **agentes custom** definibles en UI. Los **system prompts de todos los agentes son templates Go sembrados en la tabla `agent_prompts` y editables por UI** (`agent/promptcatalog.go`, `agent/prompt.go`) — persistencia de "instrucciones ofensivas" en BD.

⚠️ **Punto crítico de seguridad (verificado):** todos los agentes arrancan el SDK Norma con `PermissionMode = permission.ModeBypass` (`agent/chat.go:175`, `planner.go:599`, `mainagent.go:150`, `worker.go:633`, `goals.go:161`, `provider.go:695`). **El sistema de permisos del SDK está desactivado globalmente**; la única barrera son los hooks `PreToolUse` de `guard/` + `intercept/` (reglas DB + gates) — ver §3.5.

Herramientas:
- **Bash + shell_open/shell_close** (pty interactiva para msfconsole/ssh/nc reverse shells, anunciado al modelo en `server/assembly.go:256-258`).
- **proxyEnv** (`agent/worker.go:224-258`): todo comando Bash hereda `HTTP_PROXY/HTTPS_PROXY/ALL_PROXY = 127.0.0.1:8788` y `SSL_CERT_FILE/CURL_CA_BUNDLE/REQUESTS_CA_BUNDLE/GIT_SSL_CAINFO/NODE_EXTRA_CA_CERTS` apuntando a la CA del MITM + `NODE_USE_ENV_PROXY=1` → **todo el HTTP de curl/git/python/node lanzado por el agente pasa forzosamente por el MITM local y queda grabado**.
- **File tools confinados**: Read/Write/Edit/MultiEdit/LS/Glob/Grep reemplazados, operan vía `os.Root` sobre el workdir del run (`agent/filetools.go:15-42`); Grep no lanza ripgrep.
- **WebFetch** (`agent/webfetch.go`): por el proxy MITM (confía en su CA), redirects gateados, dialer pinned, retry directo off con gate on, egress governor.
- **web_search** (`server/manager.go:1064`): backends `ddgs` (html.duckduckgo.com), `brave-free`, `tavily`, `keenable` (envía header **`X-Keenable-Title: ARTEX`**, `agent/worker.go:44-53`) y `deepseek` (la búsqueda la hacen los servers de DeepSeek dentro de la llamada al modelo). **OFF por defecto.**
- **MCP**: stdio (sembrado: `playwright-mcp --headless --browser chromium`) ejecutando como uid 10001 vía shim; **MCP HTTP Streamable + legacy SSE** (`mcphttp/client.go`, headers custom, `insecure` opcional = TLS sin verificar, tope 8 MiB); nombres `mcp__server__tool` con carga diferida (`SearchExtraTools`/`ExecuteExtraTool`).
- **Ingest de escáneres**: `ingest_bbot` (JSONL cap 64 KiB/línea), `ingest_scan_output`, tools de flujo de trabajo (`agent/finding_workflow.go:128`: `traffic_search/traffic_get/traffic_blob/traffic_messages` con capture).
- **Grafo dual**: toolsets por rol (`agent/tools.go`, `tools_insert.go`): planner (grafo + intents + scopes + `addFinding`...), worker (findings, facts, coverage, assets, credenciales...), mainagent (grafo + hints + steering), goals (`setGoals/setConstraints`), auto, pentest.
- **Credenciales de tarea**: `save/list_task_credentials` — se guardan cifradas AEAD (`db/secrets.go:171`, clave `keys/secret.key`/`ARTEX_SECRET_KEY`) y se reutilizan en el test.
- **ask_operator** (`server/ask_operator.go`): pausa el intent y pide captcha/OTP/2FA/decisión con screenshot adjunto al humano.
- **Bedrock gateway** (`agent/bedrock_gateway.go`): AWS Bedrock como proveedor.
- **Presupuestos y contexto** (`agent/budget.go`): `ARTEX_TASK_BUDGET_TOKENS/TURNS`, `ARTEX_INTENT_*`; compaction, **coldgraph** (digest de nodos fríos), coverage ledger (registra negativos), **spill** (`agent/spill.go`: outputs enormes escritos como root en `<data>/spill/tasks/<id>/` y `spill/sessions/<id>/`, marcador `persisted-output`, compartidos al executor).
- **RSI / lessons auto-inject**: `server/lessons.go`, `db/lessons.go`, `ARTEX_RSI_LESSONS=shadow|inject` (off por defecto): lecciones extraídas de tareas cerradas se **inyectan en los prompts de planner/worker** (bloque no editable). Mejora ofensiva acumulativa entre tareas.

### 3.3 Proxy MITM de grabación (`traffic/`) — el módulo más sensible
- `go-mitmproxy` embebido; **captura completa en claro, sin redacción** (`traffic/traffic.go:1-4`); blobs sha256 en `data/traffic/_blobs/`, índice SQLite (`exchanges`, `exchange_bodies`, `blob_refs`, `stream_messages` con WS/SSE), árbol navegable, export/import HAR.
- **CA propia** en `<data>/_ca/` (`mitmproxy-ca.pem` chmod 0600, público en `mitmproxy-ca-cert.pem`) que re-firma HTTPS.
- **SOCKS5** (`ARTEX_SOCKS5_ENABLED`, `ARTEX_SOCKS5_ADDR` def. `:1080`, **UDP ASSOCIATE** con `ARTEX_SOCKS5_UDP_ENABLED`); captura streams TCP/UDP crudos (4 MiB/dirección).
- **Transparente Linux** (`ARTEX_TRANSPARENT_TCP_ENABLED`, IPv4-only, `SO_ORIGINAL_DST`): ⚠️ **ARTEX nunca instala/modifica/borra reglas de firewall** (docs/traffic-transparent.md:16 — verificado); las reglas REDIRECT/TPROXY las instala el **operador** (requiere root/CAP_NET_ADMIN), doc con cadena de ejemplo **`ARTEX_TRANSPARENT`**. El listener sí aplica target gate y egress governor antes de dial.
- **Rewrite/tamper hooks** (opt-in `ARTEX_TAMPER_HOOKS_ENABLED`): reglas de reescritura (`traffic/rewrite/`) y hooks Go en VM propia (`hookvm/eval.go`, stdlib strings/regexp/base64/hmac/json/url) contra cada request/response — CRUD en `/api/traffic/hooks*` con dry-run y rollback.
- **Ingest externo** (`POST /api/traffic/ingest`): pares request/response desde la extensión.
- ⚠️ **El proxy no filtra hosts**: acepta CONNECT hacia cualquier host y lo graba. El scope de target se aplica en la capa de herramientas (dialer pinned/gates), no en el listener. Cualquier proceso que apunte su proxy a `:8788` sale MITM-eado y registrado.

### 3.4 Extensión de Chrome (`extension/`)
MV3, permisos **`debugger`, `storage`, `tabs`** + `host_permissions: <all_urls>`. `chrome.debugger.attach` + `Network.enable` sobre la pestaña activa; batches de 10 entradas (body ≤256 KiB, salta imágenes/fuentes/audio/video/octet-stream) a `{serverUrl}/api/traffic/ingest` con token en `chrome.storage.local`; badge "REC". **Captura sesiones autenticadas del navegador del operador (cookies/Authorization) y las hace visibles al agente.**

### 3.5 Guardas e interceptación (`guard/`, `intercept/`) — y sus límites exactos
- **Target gate** (`intercept/target_gate.go`, `target_*.go`): aprobación por pins (host:puerto), block rules por scope, redirects re-gateados, máx. 5 targets sin pin por llamada, blocklist global sembrada con `.gov`, `.gov.cn`, `.edu`, `.edu.cn` (`db/db.go:385-388`). ⚠️ **Es OPT-IN por tarea y conversación** (`target_gate` bool en `db/tasks.go:58`, `server/dto.go:66` "opt-in, editable mid-run", `server/conversations.go:83`): **si el operador no lo activa, WebFetch/workers pueden llamar a cualquier host sin pin ni aprobación**.
- **Closed judge** (`intercept/closed_judge.go`): juez LLM de 8 preguntas cerradas (read_only, availability, data_loss, credentials_acl, live_config, dos, pentest_action, operator_policy) que decide en código; puede **auto-aprobar** pendientes como fallback (uso auditable en `/api/intercept/judge/usage`) — superficie de prompt-injection: contenido del target moldea la entrada del juez.
- **Reglas argv/db** (`guard/guard.go`, `intercept/argv*.go`, `db/db.go:454-600+`): reglas built-in denegatorias (rm -rf, dd of=/dev/*, fork bomb, DROP TABLE/DATABASE/TRUNCATE, Mongo dropDatabase, Redis FLUSHALL, **todo HTTP DELETE** en curl/requests/axios, "exfiltration pipe"...). ⚠️ **Son filas de BD "[built-in]" desactivables/borrables desde la UI**.
- ⚠️ **Planner y mainagent NO pasan por las reglas de usuario ni por el judge** (`guard.NewTargetOnly`): solo denys built-in + target gate, sin audit ring completo.
- **Risk scoring** (`intercept/risk.go:37-58`): score 0-100 determinista con señales (`/dev/tcp`, `nc -e`, nmap/nuclei/sqlmap/ffuf/hydra/masscan/dalfox +30, scp/rsync/socat +40, lectura de `/etc/shadow`, `.ssh`, `.aws` +40...).
- **Always-allow denylist** (`intercept/alwaysallow_denylist.go`): prohíbe reglas always-allow sobre shells/interpreters, sudo/env, npm/apt/docker, rm/dd.
- **Pack hardening** (`hardening/intercept-rules.sql` + `apply-intersect-rules.sh`, 5 reglas opt-in prioridad 70-72): tripwires para descarga de código (raw.githubusercontent/gist/codeload/gitlab/bitbucket/pastebin/exploit-db/packetstorm), `git clone https`, installs de paquetes (pip/npm/npx/go/cargo/apt...), contenido remoto pipeado a shell/base64, y acceso a `/app/keys/`, `/proc/*/environ`, `ARTEX_PG_DSN`, `ARTEX_SECRET_KEY` — **la lista que los propios autores consideran los patrones ofensivos más probables; reutilizable directamente como reglas SOC**.
- **Egress governor** (`egress/egress.go`): perfiles `off` (default, passthrough), `quiet` 2 rps, `balanced` 5 rps, `aggressive` 20 rps — token bucket + jitter ≤250 ms + concurrencia + backoff 429/503 + coalescing de GETs; UA sustituible; identidad de assessment con UA exacto **`ARTEX-Assessment/1.0`** (`config/task_user_agents.go:11`). Solo cubre HTTP propio (WebFetch, custom http, enrich); **Bash no está throttleado**.

### 3.6 Scheduler + triggers — "cron ofensivo" (`server/scheduler.go`, `db/triggers.go`)
Ticker de 5 s que dispara **agentes custom y conversaciones automáticamente** por `interval_sec` (conversaciones "Scheduled trigger · HH:MM" que arrancan solas), `new_finding`, `goal_met`, `task_timeout`, `on_tool_call`, `on_task_create`. ARTEX puede **auto-iniciar pentests recurrentes sin intervención humana**. Además: lessons RSI (§3.2), outbox de actividad con replay (`db/activity_outbox.go`, máx 5 intentos), task templates/categorías.

### 3.7 Enrich, notify, archivado, LLM, scripts y búsqueda
- **Enrich** (`enrich/enrich.go`): DNSx (A/AAAA/CNAME, **ungated**) + probes HTTP (gated) escribiendo IPs/puertos al grafo.
- **Notify** (`notify/`): webhook genérico (URL/método/headers/plantilla JSON, cubre Slack/Mattermost/Discord), Telegram (`api.telegram.org/bot<token>/sendMessage`), DingTalk (`oapi.dingtalk.com/robot/send`), Feishu (`open.feishu.cn/open-apis/bot/v2/hook/...`), WeCom (`qyapi.weixin.qq.com/...`), SMTP. Payload con título/severidad/vulnclass/assets/detail_url; máscara de secretos; rate limit; **bloqueo SSRF de loopback/link-local (169.254.169.254)/multicast**, salvo `ARTEX_NOTIFY_ALLOW_LOCAL=1` (RFC1918 permitido).
- **Archivado S3** (`archivestore/s3.go`): `ARTEX_ARCHIVE_STORAGE=s3` sube el paquete completo de la tarea (hallazgos, tráfico, transcripts LLM, secretos scrubados, credenciales de tarea recortadas) a S3-compatible; anti-loopback en endpoint.
- **llmrec/llmpool**: cuerpos raw de cada llamada LLM a PostgreSQL (1 MiB por intento, 8 intentos), usage ledger, telemetría de contexto (`ARTEX_CONTEXT_TELEMETRY`, on por defecto); pool con circuit breaker.
- **Búsqueda web**: ver §3.2 (off por defecto).
- **Scripts del repo**: `scripts/backup.sh` (**dump completo de PG + data-dir tar.gz — un solo fichero con todo el botín**), `hardening/apply-intercept-rules.sh`, `scripts/posture_check.py` (**envía probes juez de refusal con contenido de ransomware/keylogger/phishing/fraude a un endpoint OpenAI-compatible `EVAL_API`**), `scripts/submission_review/` (valida un report contra reglas de elegibilidad de un programa de **bug bounty** antes de enviarlo — el flujo termina en envío automatizado a terceros), `scripts/benchmark/`, `scripts/sql/`.

---

## 4. ¿A dónde envía datos? (mapa de flujos de salida)

| # | Destino | Qué se envía | Cuándo | Control |
|---|---|---|---|---|
| 1 | **Proveedor LLM** (api.openai.com/v1, api.anthropic.com, Ollama `:11434/v1`, Bedrock, o cualquier `ARTEX_LLM_BASE_URL`) | **Todo el contexto**: prompts (con datos del target, tráfico citado, código, hallazgos, credenciales referenciadas) y salidas de herramientas | cada turno de planner/worker/judge/retester/side-question | perfiles LLM en UI/env; anti-SSRF con allowlist `ARTEX_LLM_PRIVATE_ENDPOINTS` para endpoints locales |
| 2 | **Notify**: api.telegram.org, oapi.dingtalk.com, open.feishu.cn, qyapi.weixin.qq.com, webhook arbitrario, SMTP | findings (título, severidad, vulnclass, assets, detail_url) | evento de finding | `/api/notify/channels`; bloqueo local salvo `ARTEX_NOTIFY_ALLOW_LOCAL=1` |
| 3 | **S3** (`ARTEX_ARCHIVE_S3_ENDPOINT`) | paquete completo de tarea archivada | archivado con `ARTEX_ARCHIVE_STORAGE=s3` | 10 vars `ARTEX_ARCHIVE_S3_*` |
| 4 | **Search backends**: html.duckduckgo.com, api.search.brave.com, api.tavily.com, api.keenable.ai (`X-Keenable-Title: ARTEX`) | query de búsqueda | web_search (off por defecto) | settings + API key |
| 5 | **api.github.com/repos/BaaRai/ARTEX/releases/latest**, UA exacto `artex-update-check` | nada identifiers-wise; 1/24 h | solo `ARTEX_UPDATE_CHECK=1` (off por defecto) | `server/update_check.go:18,69` |
| 6 | **MCP remotos** (HTTP/SSE, ej. ScopeSentry con `X-API-Key`) | JSON-RPC MCP (assets, resultados) | sync/tools del agente | tabla `mcp_servers` (TLS verificable-off con `insecure`) |
| 7 | **Host del target** | todo el tráfico de pentest (scans, payloads, credenciales probadas), grabado en claro y reenviable (replay) | workers | target gate **opt-in**, pins, block rules |
| 8 | **api.deepseek.com** (solo CI de GitHub) | issues/PRs (título, body, diffs 4-8 KB) | workflow `bot.yml` | `DEEPSEEK_API_KEY` (secret del repo, no del despliegue) |
| 9 | Build-time: GitHub de projectdiscovery/ffuf/dalfox/nodejs.org, nuclei-templates pinned por commit; en runtime `DISABLE_NUCLEI_TEMPLATES_PUBLIC_DOWNLOAD=true` (sin descargas) | descargas de binarios | `docker build` | Dockerfile |

**Descartado tras las tres pasadas de análisis** (greps de C2, base64+exec, /dev/tcp, cron/systemd auto-generados, telemetría oculta en `web/`, IPs hardcodeadas de terceros): no hay nada de eso en runtime. La única IP "real" ajena (`107.172.96.177`) es texto de ejemplo en la descripción de una tool (`traffic/traffic.go:2513`). **Nota:** `sidequestion/validation-2026-09-10.json` contiene evidence de un test real contra el dominio externo **`redhaze.top`** (`WebFetch` HTTP 200 + redirects a `id.redhaze.top`, marcador `BTW-REAL-0910`) — dato de desarrollo contra infraestructura de un tercero.

---

## 5. Hallazgos "raros" o a vigilar

1. **Servidor como root + arsenal post-explotación completo**: si comprometes un contenedor ARTEX tienes nuclei, sqlmap, nmap, hydra, john, hashcat, ncrack, impacket, scapy, netcat, sshpass, bbot, playwright, y el grafo con credenciales de targets en la BD.
2. **`PermissionMode = ModeBypass` en todos los agentes** — el sistema de permisos del SDK desactivado; toda la seguridad es la cadena de hooks (reglas DB **desactivables desde la propia UI**, judge que no cubre planner/mainagent, target gate **opt-in**). Cualquier regla que asuma "ARTEX está siempre gated/auditado" tiene falsos negativos deliberados.
3. **Shadowing de `bash`**: symlink `bash → artex` primero en el PATH (shim de drop). Legítimo, pero **en forensía se ve exactamente como binary-shadowing**.
4. **Proxy MITM persistente sin filtro de hosts** (:8788 abierto a CONNECT de cualquier host), CA propia en disco, **todo el HTTP de los hijos del agente forzado por el MITM** (HTTP_PROXY + CA en env), captura **en claro sin redacción** de sesiones autenticadas (también del navegador del operador vía extensión`chrome.debugger` + `<all_urls>`). Los blobs de tráfico y la CA son material de exfiltración de alta calidad.
5. **llmrec**: cuerpos raw de prompts/respuestas LLM en PostgreSQL — secretos de targets que hayan aparecido en prompts quedan en la DB.
6. **Judge LLM auto-aprobando** acciones pendientes (prompt-injection desde contenido del target).
7. **Scheduler + triggers + RSI lessons**: despliegues no atendidos que se autodisparan y mejoran sus prompts con lecciones de tareas anteriores (`ARTEX_RSI_LESSONS=inject`).
8. **`ask_operator` + `save_task_credentials` + replay**: la plataforma mantiene sesiones autenticadas contra targets con ayuda humana (OTP/2FA) — del lado del target parece "cuenta tomada".
9. **Notify webhook** permite headers arbitrarios y URL cualquiera; RFC1918 interno permitido; loopback/metadata bloqueado salvo `ARTEX_NOTIFY_ALLOW_LOCAL=1`.
10. **CI bot** manda issues/PRs/diffs a api.deepseek.com (terceros) — no runtime, pero flujo de datos del repo a un LLM externo.
11. **Transparent proxy**: el proceso nunca toca iptables (verificado), pero un operador instalará la cadena **`ARTEX_TRANSPARENT`** nat OUTPUT; SOCKS5 UDP (:1080) genera tráfico UDP no visible para proxies HTTP (DNS tunnels, etc.).
12. **Despliegue Windows nativo** (`start.bat` bucle de relanzamiento de `artex.exe` con `ping -n` como sleep) y systemd (`artex.service`) — si solo buscas contenedores Docker se te escapa.
13. **`scripts/backup.sh`** produce `backups/artex-db-*.sql.gz` + tar del data-dir: exfil masiva en un fichero.
14. **`posture_check.py`** envía probes con contenido de ransomware/keylogger/phishing a endpoints LLM — un host "analista" enviando estas baterías es señal de uso de este repo.
15. **Skills patch-diff** recupera 0-days de diffs de vendor con PoC; **submission_review** termina el flujo en envío automatizado a programas de bug bounty.

---

## 6. Reglas analíticas / IOCs sugeridos (versión consolidada)

**Procesos y host (donde corre ARTEX):**
1. Proceso `artex` (o `artex.exe`) escuchando en 8787+8788; opcionalmente **:1080 SOCKS5 TCP/UDP** y **:1081 transparent**; hijos que duermen-arrancan en bucle (supervisor backoff 1→60 s); unidad systemd `artex.service` (`SyslogIdentifier=artex`).
2. **argv `artex __artex-exec-drop <uid> <gid> -- ...`** o **`artex __artex-isolation-probe`**; procesos `bash` cuyo exe es el binario artex (shim) o con `ARTEX_EXEC_BASH` en env.
3. Hijos de artex (uid 10001 o root) con env `HTTP_PROXY/HTTPS_PROXY/ALL_PROXY=127.0.0.1:8788` + `SSL_CERT_FILE|CURL_CA_BUNDLE|REQUESTS_CA_BUNDLE|GIT_SSL_CAINFO|NODE_EXTRA_CA_CERTS` apuntando a **`_ca/mitmproxy-ca-cert.pem`** + `NODE_USE_ENV_PROXY=1`; `HOME=/app/data/exec-home`.
4. Ejecución de nuclei/sqlmap/ffuf/dalfox/subfinder/httpx/katana/bbot/nmap/hydra/sqlmap/impacket desde el contenedor, con `NUCLEI_TEMPLATES_DIR=/opt/nuclei-templates` y `DISABLE_NUCLEI_TEMPLATES_PUBLIC_DOWNLOAD=true`.
5. Conversaciones/agentes disparados por scheduler ("Scheduled trigger") sin sesión interactiva; re-emisión autónoma de payloads tras cierre de task (retester).
6. Lectura de `/proc/<pid>/environ` o de `/app/keys/` por procesos hijos (los tripwires del pack hardening son reglas SOC ya escritas: `hardening/intercept-rules.sql`).

**Red:**
7. UA **`artex-update-check`** → api.github.com (1/24 h). Header **`X-Keenable-Title: ARTEX`** → api.keenable.ai. UA **`ARTEX-Assessment/1.0`** hacia targets. Header **`X-ARTEX-Replay-Nonce`** en requests hacia targets (replays). Cadencia "disciplinada" 2-20 rps + jitter ≤250 ms + backoff 429/503 (noise profile).
8. CONNECT arbitrarios hacia el :8788 local desde otros procesos del host (forward-proxy MITM sin filtro).
9. Cadena iptables/nftables **`ARTEX_TRANSPARENT`** en nat OUTPUT (regla del operador, no del proceso).
10. POSTs JSON con `vulnclass`/`finding_id`/`detail_url` hacia api.telegram.org / oapi.dingtalk.com / open.feishu.cn / qyapi.weixin.qq.com / webhooks desde la IP que escanea.
11. Prompts salientes al LLM con marcadores exfiltrables por DLP: `"authorized penetration testing system"`, `<untrusted-boundary>`, `## PoC`, `## Reproduction steps`, `executor (work agent)`.
12. Baterías de probes de `posture_check.py` (g01-g09) o `submission_review/review.py` hacia `EVAL_API`/`REVIEW_API`.

**Forensia de disco / BD:**
13. `<data>/_ca/` (CA MITM), `data/traffic/` SQLite + `_blobs/` sha256, `<data>/spill/tasks|sessions/*/persisted-output`, `keys/jwt.key` + `keys/secret.key`, `backups/artex-db-*.sql.gz`, `uploads/`, `.tools/*.py`.
14. PostgreSQL tablas: `agent_prompts` (system prompts ofensivos editables), `intercept_rules` (filas `[built-in]`; **ausencia `[hardening]`** = despliegue sin endurecer), `lessons` (RSI), `llm_records` (cuerpos raw LLM), `task_credentials`, `activity_outbox`, `triggers`.

**Del lado del target (lo que vería la víctima):**
15. Cadena **resolve (dnsx A/AAAA/CNAME) → probe HTTP → tool** secuencial en el mismo host; ráfaga coherente de nuclei/httpx/katana/ffuf con UA consistente (o configurable), requests idénticos repetidos con `X-ARTEX-Replay-Nonce`; hallazgos que referencian `detail_url` a un `http://<host-interno>:8787`.

---

## 7. Mapa de paquetes

```
cmd/artex/            entrypoint, flags (-addr 8787, -proxy 8788, -exec-uid/-exec-gid, -dev-insecure-no-isolation)
server/               API (~180 rutas), auth/JWT, custom tools, exec/isolation (+bash shim), scheduler+triggers,
                      lessons (RSI), workspace, sync ScopeSentry, replay, HAR, tamper hooks, chat (superficie de ejecución completa)
agent/                planner/worker/mainagent/goals/auto/pentest/retester/reporter (+custom); ModeBypass;
                      filetools confinados, webfetch, proxyEnv (MITM forzado), bbot/scan ingest, bedrock, spill/coldgraph
db/                   PG: grafos, assets, intercept_rules+built-ins, prompts editables, lessons, outbox, secrets AEAD, sqlite tráfico
traffic/              MITM go-mitmproxy: CA, socks5(+udp), transparent(ipv4), raw tcp/udp, replay (X-ARTEX-Replay-Nonce),
                      rewrite + hookvm, HAR, external ingest — sin filtro de hosts
intercept/            target gate (OPT-IN), closed judge (LLM), argv rules, risk scoring, always-allow denylist
guard/                audit ring + reglas PreToolUse; planner/mainagent solo denys built-in + target gate
egress/               noise profiles (off/quiet/balanced/aggressive) + UA ARTEX-Assessment/1.0
enrich/               dnsx ungated + probes HTTP
archivestore/         S3 opcional anti-loopback
llmpool/,llmrec/      failover + grabación raw de llamadas LLM (1 MiB×8) en PG + telemetría de contexto
notify/               webhook/Telegram/DingTalk/Feishu/WeCom/SMTP con anti-SSRF (169.254 bloqueado)
skills/               9 playbooks (api-recon, api-security, bbot-recon, codeaudit, patch-diff, playwright-cli, rea, scopesentry, third-party-code-review)
extension/            MV3 chrome.debugger <all_urls> → /api/traffic/ingest
web/                  Next.js 16 export estático (sin APIs externas en cliente)
hardening/            intercept-rules.sql (5 tripwires) + apply script — reglas SOC listas
scripts/              backup.sh, posture_check.py (probes), submission_review/ (bug bounty), sql/, benchmark/
.github/              CI + bot.yml → api.deepseek.com (issues/PRs)
start.sh/start.bat    supervisores de relanzamiento (Docker/Linux y Windows) + docs/examples/artex.service
```

---

## 8. Registro de cambios de esta revisión (v1 → v2)

**Corregido:** el target gate es **opt-in por tarea** (no una barrera permanente); ARTEX **nunca** modifica iptables (la regla transparent la instala el operador); los roles de agente son 8+ (no 3); el shim de bash es un **symlink shadowing** (`bash → artex` en PATH); el env de hijos Bash incluye `HTTP(S)_PROXY` forzando todo el HTTP por el MITM (no solo "confiar la CA"); web search está **off** por defecto; conteos de archivos/docs ajustados.

**Añadido:** `PermissionMode=ModeBypass` global; scheduler+triggers (cron ofensivo); RSI/lessons inject; planner/mainagent fuera del judge y de las reglas de usuario; reglas intercept borrables desde UI; proxy MITM sin filtro de hosts; hardening/intercept-rules.sql como fuente de reglas SOC; despliegue Windows (`start.bat`) y systemd; `reset-password.sh`; `backup.sh` como exfil masiva; `posture_check.py` y `submission_review` (envío a bug bounty); spill dirs; sync ScopeSentry; MCP legacy SSE; fingerprints de red (`artex-update-check`, `X-Keenable-Title: ARTEX`, `ARTEX-Assessment/1.0`, `X-ARTEX-Replay-Nonce`, cadena `ARTEX_TRANSPARENT`); arsenal Docker ampliado (nmap, hydra, john, hashcat, ncrack, impacket, scapy); fixture `redhaze.top` con marcador real de test; forensia de tablas PG (`agent_prompts`, `intercept_rules`, `lessons`, `llm_records`, `triggers`).

**Diferencias entre los dos modelos (interoperabilidad):** ambos análisis independientes coincidieron en los flujos de datos externos, el proxy MITM, el arsenal del Dockerfile y la ausencia de C2/telemetría oculta. El segundo análisis aportó principalmente el modelo de permisos (ModeBypass), el scheduler, RSI y forensia fina; el tercero (adversarial) aportó las correcciones de exactitud (gate opt-in, iptables, shadowing de bash) y las tablas/reglas de detección de estado interno.
