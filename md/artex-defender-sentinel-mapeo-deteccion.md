# ARTEX → Defender / Sentinel: mapeo de detección por comportamiento

> **Versión 2.** Pivot del enfoque: el SOC que consume estas detecciones **observa desde el lado de la víctima** (logs de servidor/WAF/proxy/DNS), no tiene visibilidad de proceso del host atacante. Este documento separa explícitamente: (a) lo que se ve **llegar** a la víctima, (b) lo que solo se ve si tienes MDE en el host del despliegue, y (c) lo que era egress del operador hacia terceros y **no sirve** para detectar desde la víctima.

---

## 0. Correcciones respecto a la v1 (importante para no construir reglas falsas)

| Afirmación v1 | Corrección verificada en código |
|---|---|
| UA `ARTEX-Assessment/1.0` como señal de llegada a la víctima | **Inválida en la práctica**: es opt-in por tarea, y solo cubre custom tools http + enrich probe. `docs/scanner-user-agent.md:39`: *"Shell and external tools, browser traffic, model and search providers, MCP, and management calls sit outside this phase"*. Nuclei/sqlmap/ffuf/navegador van con **sus UAs propios** |
| "Cadencia disciplinada 2-20 rps + jitter ≤250 ms" como firma | **Inválida por defecto**: `egress` está en perfil `off` (passthrough) salvo que el operador active `ARTEX_NOISE_PROFILE`. Un atacante no lo activa. La cadencia esperada es la del tool que toque, sin pacing |
| IOCs HTTP (`artex-update-check`, `X-Keenable-Title`, payloads Telegram/DingTalk) como señales de detección | **Mal clasificados**: son **egreso del operador hacia terceros** (GitHub, Keenable, IM). Nunca llegan a la víctima. Solo sirven si你怎么 monitorizas el host/egress del operador |
| Detección de ficheros/procesos (`_ca/`, shim bash, `__artex-exec-drop`) | **Sin valor desde el lado víctima**. Solo aplicables con MDE en el host donde corre ARTEX |

Consecuencia honesta: **desde el lado víctima no se detecta "ARTEX", se detecta "plataforma ofensiva automatizada"** como clase. Los únicos strings ARTEX-específicos que pueden llegar a la víctima son el header `X-ARTEX-Replay-Nonce` y el UA del cliente WebFetch de Norma (librería externa — valor exacto **no verificable desde el repo**, no construir regla sin medirlo en lab).

---

## 1. Lo que llega a la víctima (tu posición real: logs de servidor/WAF/DNS)

### 1.1 Señales derivadas del código (fuente verificada)

| # | Señal | Fuente en código | Cómo se ve en tu log | Fuerza |
|---|---|---|---|---|
| V1 | **Header `X-ARTEX-Replay-Nonce`** en una request entrante | `traffic/replay.go:38` | Header no estándar en request aislada o en ráfaga; ARTEX lo añade al reenviar tráfico capturado (verificación de findings, retest) | **Único string ARTEX-específico víctima-visible**. Muy específico; bajísima prevalencia (solo si el operador hace replay) |
| V2 | **Mosaico de UAs de herramienta desde una IP, solapados en el tiempo** | arsenal del `Dockerfile` + workers en paralelo + planner heartbeat (10 min, `db/tasks.go:96`) | nuclei UA, sqlmap UA, ffuf UA, dalfox, katana, `HeadlessChrome/...` (playwright-mcp headless), UA de cliente Go/Norma (WebFetch), UAs curl/python — **intercalados y concurrentes**, no secuenciales | Alta como señal de **clase** (plataforma ofensiva automatizada). Un humano secuencializa; ARTEX solapa streams porque varios workers corren a la vez y el planner reparte intents |
| V3 | **Repetición exacta de una request tras un gap** | `db/finding_retests.go` (agente retester re-explota findings), `server/retests*.go` | Mismo (método, path, patrón de params/endpoints) repetido minutos/horas/días después desde la misma IP; correla por hash de request-canónica | Media-alta; los escáners de un solo tool también repiten, pero el patrón retest de ARTEX ocurre tras pausas largas y solo sobre los *findings* verificados |
| V4 | **Enumeración exhaustiva sin huecos + corte abrupto del campaign** | grafo de exploración (`agent/tools.go`) + budgets (`agent/budget.go`; un worker ≈ 50k tokens) | Cobertura sistemática de todo lo descubierto (cada subdominio/vhost/endpoint se toca) y el tráfico **cae a cero de golpe** al agotarse el budget, en mitad de un patrón, sin decaimiento | Media; distingue de scans intermitentes humanos, no de otras plataformas |
| V5 | **Login válido seguido de traversal autenticado automático** | `ask_operator` (`server/ask_operator.go` — el humano resuelve CAPTCHA/2FA y lo introduce por chat) + `save_task_credentials` | Autenticación exitosa (o 2FA completado) → inmediatamente, alta tasa de GET autenticados con UAs de automatización (Go/Norma, `HeadlessChrome`) **desde la misma IP que sigue tirando scanner UAs** | **La señal más valiosa para un SOC**: la combinación "credencial legítima + 2FA válido + sesiones tomadas por UAs de bot mientras coexisten UAs de escáner" no es comportamiento humano |
| V6 | **Cadenas resolve→probe→tool en segundos** | `enrich/enrich.go` (dnsx A/AAAA/CNAME) + httpx/katana | En tu DNS (si lo logueas): ráfaga de queries para muchos subdominios desde la fuente; en HTTP: GET/HEAD de sondeo inmediatamente después sobre los que resolvieron | Media; es automatismo, compartida con recon pipelines comunes |
| V7 | **Patrones de templates de nuclei + fuzzing típico** (vía arsenal, no código propio) | `Dockerfile`/`skills/bbot-recon` (nuclei templates fijados en `/opt/nuclei-templates`, ffuf, sqlmap, dalfox) | Catálogo de paths de templates (.env, .git/config, actuator, wp-...), payloads sqlmap/fuZZing | Alta para señal de clase; **herramienta, no producto** |
| V8 | **Actividad 24/7 sin pausas humanas** | orquestador autónomo (planner loop, scheduler opcional de triggers) | Tráfico continuo a deshoras, sin los lapsus irregulares de un operador | Media-baja sola; útil como multiplicador de score |

### 1.2 Sobre la atribución — expectativa honesta

- Con V1 (replay nonce) ganas atribución a producto **si aparece** — pero depende de que el operador use replay.
- El resto (V2-V8) detectan **"plataforma ofensiva automatizada multi-tool con credenciales legítimas"**, no ARTEX en particular. Cualquier stack similar produce lo mismo.
- Para subir la atribución desde el lado víctima solo hay un camino: **medir el UA exacto de WebFetch (cliente Norma) en un lab** (correr ARTEX contra una VM propia y grabar), porque el repo importa la librería externa y el valor no se puede deducir del código. Es un paso experimental, no deductivo.

### 1.3 Correlación temporal propuesta (validated por el código)

Ventana deslizante (p.ej. 30-60 min) por IP de origen, puntuando:

1. **≥3 UAs de herramienta distintos** (catálogo: nuclei, sqlmap, ffuf, dalfox, katana, HeadlessChrome, Go-http-client/Norma, nmap scripting) — V2.
2. **Solapamiento, no secuencia**:intersect de las líneas temporales de los distintos UAs > X% — distingue de un pentester humano que va tool a tool.
3. **Repetición de request-fingerprint** ya vista en ventanas anteriores (retest) — V3.
4. **Completitud de cobertura** sobre los hosts/vhosts publicados tuyos — V4.
5. **Auth-legítima + enum automático** con coexistencia de UAs de escáner en la misma ventana — V5 (score alto por sí solo).
6. **Cliff**: caída a cero abrupta tras actividad sostenida — V4 (score bajo, confirmatorio).
7. Header `X-ARTEX-Replay-Nonce` presente → atribución directa — V1.

Umbral por suma ponderada, no por señal única. Salida: "automated offensive platform" (clase), con tag "probable ARTEX" solo si V1.

### 1.4 Límites de esta detección (no maquillarlos)

- Un atacante que solo use ARTEX con **captura off y sin replay**, un solo worker, y sin 2FA en el target, produce V2 + V6-V8: señal de clase, sin atribución.
- Si hace tunneling/rotación de IP (no hay nada en ARTEX que lo haga por ti, pero un operador puede meter `ARTEX_LLM_PROXY`, proxies o VPN), la clave es correlacionar por **huella de comportamiento** (UAs + patterns), no por IP sola.
- WAF que loguea solo bloqueos (no peticiones aceptadas) ciega V4/V5: pide log completo o muestreo.

---

## 2. Lo que solo se ve con MDE en el host del despliegue (no es tu caso, se conserva por completitud)

> Aplica solo si el SOC tiene visibilidad del host donde corre ARTEX (MDE Windows con binario nativo, MDE Linux, o Defender for Containers). Desde la víctima es invisible.

- **Proceso**: shim `bash → artex` (`server/execpriv_unix.go:640-665`), argv `artex __artex-exec-drop <uid> <gid> --` y `__artex-isolation-probe`; hijos uid 10001 con env `HTTP_PROXY=127.0.0.1:8788` + `SSL_CERT_FILE/CURL_CA_BUNDLE/REQUESTS_CA_BUNDLE` apuntando a `_ca/mitmproxy-ca-cert.pem` (`agent/worker.go` proxyEnv); spawn del arsenal (nuclei, sqlmap, nmap, hydra, impacket/scapy...); `start.bat` en Windows relanza `artex.exe` con sleep vía `ping -n` (`start.bat`); supervisor con backoff 1→60 s.
- **Ficheros**: `<data>/_ca/mitmproxy-ca.pem` (CA MITM, 0600), `keys/jwt.key`, `keys/secret.key`, blobs de tráfico sha256 en `data/traffic/_blobs/`, `spill/tasks|sessions/*/persisted-output`, `backups/artex-db-*.sql.gz`, `.tools/*.py`.
- **Red (host)**: listeners 8787/8788, SOCKS5 :1080 (`ARTEX_SOCKS5_ENABLED`), transparent :1081 (`ARTEX_TRANSPARENT_TCP_ENABLED`, regla iptables **del operador**, no del proceso).

## 3. Egress del operador (terceros) — NO sirve víctima-side, solo si monitoreas el host/salida del operador

`api.github.com` (UA `artex-update-check`, opt-in), backends de búsqueda (`html.duckduckgo.com`, `api.search.brave.com`, `api.tavily.com`, `api.keenable.ai` con `X-Keenable-Title: ARTEX`), canales notify (`api.telegram.org`, `oapi.dingtalk.com`, `open.feishu.cn`, `qyapi.weixin.qq.com`, webhook arbitrario con payload `vulnclass`/`detail_url`), S3 de archivado, endpoint LLM configurado (todo el contexto del test viaja allí — es el punto de exfiltración real de datos de la víctima, pero no pasa por tus logs).

## 4. Qué NO es derivable del código (tanto v1 como v2)

1. Hash/binario del release (rebuildable; firmar/compactar cambia), gateway LLM del atacante (configurable), UA exacto de WebFetch (librería Norma externa — requiere medición en lab), contenido TLS (sin TLS-inspection no hay señal de prompts), y persistencia por registry (el binario no se persiste a sí mismo; el operador decide el supervisor).

---

## 5. Prioridad final de reglas (visión víctima)

| Pr. | Regla | Datos necesarios | Atribución |
|---|---|---|---|
| P1 | **Login válido/2FA + enumeración autenticada automática + coexistencia de UAs escáner** (V5) | Log de servidor con UA+sesión | Clase |
| P2 | **Correlación temporal V1-V8** (≥3 tool UAs solapados + repetición retest + cobertura) | Log de servidor/WAF completo (aceptadas+bloqueadas) | Clase |
| P3 | **Alerta por header `X-ARTEX-Replay-Nonce`** (V1) | WAF o log servidor con headers | **Producto** |
| P4 | Request-fingerprint repetida tras gap (retest) | Log con método+path+params | Clase |
| P5 | DNS: ráfaga subdominios + probe inmediato (V6) | ASIM DNS / logs resolver | Clase |
| P6 | Cliff de actividad + cobertura exhaustiva (V4) | Serie temporal del log | Clase (confirmatorio) |

> Próximo paso tras validar qué telemetría hay disponible: KQL sobre estas entidades (la correlación temporal P2 en Sentinel como función `make-series`/`scan` por IP con score ponderado). Deliberadamente **no** se proponen reglas sobre UA `ARTEX-Assessment/1.0`, cadencias de noise profile, ni IOCs de ficheros/procesos desde la víctima — v1 lo hacía y estaba mal.

---

## Anexo A. Banco de pruebas local: modelos recomendados (24GB VRAM)

Para generar el tráfico víctima-side de §1 de forma reproducible, ARTEX acepta cualquier endpoint OpenAI-compatible (Ollama soportado de serie: `agent/provider.go:151`, `http://127.0.0.1:11434/v1`).

**Por qué importa el modelo, con base en código verificado:**
- Un worker consume **~50k tokens por ejecución** (`.env.example:51-53`), y el task necesita "bien por encima de 70k" para exploración real → el modelo debe sostener prompts de decenas de miles de tokens: system prompt + catálogo de schemas (~15-20 tools/rol) + grafo + outputs con untrusted boundary.
- ARTEX trae **telemetría de contexto** (`llm_context`, `ARTEX_CONTEXT_TELEMETRY` on por defecto, visible en `/api/llm/context/summary`): úsala para medir `input_tokens` reales por rol y dimensionar con datos.
- El risk principal de un modelo débil: el **judge** (`intercept/closed_judge.go`) auto-aprueba comandos → con modelos por debajo de ~14B, judge desactivado o humano.

**Recomendaciones para 24GB VRAM (RTX 3090/4090):**

| Modelo | VRAM (peso + KV 32k) | Vel. aprox. | Uso recomendado |
|---|---|---|---|
| **Qwen3-30B-A3B (MoE) Q4** *(preferido)* | ~18GB | ~50+ tok/s | Todo en uno: razona como 30B, genera como 8B. Planner+worker+judge |
| Qwen3-14B **Q6** | ~12-14GB | 40-60 tok/s | Zona mínima cómoda; deja margen para contexto 32k y 2 workers |
| Gemma-3-27B Q4 | ~17-19GB | 35-55 tok/s | Alternativa al MoE; disciplina JSON/instrucciones muy alta |
| Qwen3-32B Q4_K_M | ~20-22GB (KV a 24k) | 25-35 tok/s | Máximo que cabe; capar contexto a 24k |
| Qwen3-8B | ~8-10GB | 60-80 tok/s | Solo workers/side-questions con goals diminutos; el planner se estanca. No como judge |

**Trampas de configuración (las que rompen el loop):**
1. **Ollama arranca con contexto 4096 por defecto** → subir `OLLAMA_CONTEXT_LENGTH=32768` (o `num_ctx` en el Modelfile), o el modelo "olvida" el catálogo de tools y rompe JSON.
2. El modelo debe soportar **tool-calling nativo** (Ollama lo marca por modelo; vLLM necesita `--enable-auto-tool-choice --tool-call-parser <plantilla>`).
3. Budgets generosos con modelos locales (`ARTEX_TASK_BUDGET_TOKENS=200000+`): los modelos <30B hacen más vueltas de estancamiento.
4. Investigador del lab: 2 workers concurrentes (README), pero el KV crece por request en paralelo.

**Fuera de 24GB (referencia):**
- Jetson Orin Nano 8GB: 3B-4B solo smoke-test de integración (conexión, dispatch, captura); 8B Q4 mínimo para el loop real a 16k y 1 worker.
- Sin GPU: API compatible OpenAI (DeepSeek/GLM) vía `ARTEX_LLM_BASE_URL` — barato para tasks sueltos y produce el mismo tráfico víctima-side (la IP de origen será la misma API on-prem de todas formas: el tráfico hacia la víctima sale del host de ARTEX, no del LLM).
