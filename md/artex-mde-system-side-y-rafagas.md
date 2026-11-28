# ARTEX — Detección system-side (MDE) y ráfagas a velocidad de máquina (KQL)

> Derivado del informe de Microsoft del 25-nov-2026 ("What defenders need to know about ARTEX"), **cruzado con el código fuente** (`J:\ARTEX-main\artex`), e integrado con el kit Sentinel ya validado (R1–R7, `md/artex-blue-team-kit.md` y `md/artex-soc-sesion-kql.md`).
> **Estado: SIN validar contra el workspace** (sin sesión Sentinel al redactar). Cada regla marca qué verificar primero. Las M requieren resolver el bloqueo conocido: `DeviceProcessEvents` aparecía ausente del `Usage` (veredicto de la sesión SOC).

---

## 0. Verificación previa (bloqueador conocido)

Las reglas M (system-side) solo funcionan si hay MDE en los servidores publicados. Antes de crear nada:

```kusto
// ¿Qué tablas Device* tienen ingesta real?
Usage
| where TimeGenerated > ago(7d)
| where DataType startswith "Device"
| summarize Ingerido_MB = round(sum(Quantity),0) by DataType
| order by Ingerido_MB desc
```

```kusto
// ¿Hay MDE en los servidores web víctimas (no solo en estaciones)?
DeviceProcessEvents
| where TimeGenerated > ago(7d)
| summarize Eventos = count() by DeviceName, OSPlatform
| order by Eventos desc
```

**Si `DeviceProcessEvents` sigue ausente o no hay MDE en los servers Linux publicados → abrir incidente de plataforma ANTES de crear las reglas M.** Mientras tanto, las reglas V (ráfagas) son operativas hoy con PAN/NetScaler.

---

## 1. Calibración: velocidades reales de ARTEX (del código, no estimaciones)

El governor de peticiones HTTP de ARTEX hacia la víctima (WebFetch, custom tools http, probe del enrich) define perfiles de ruido — `artex/egress/egress.go:56-64`:

| Perfil | RPS/host | Burst | Conc. por host | Jitter | Retries (429/503) |
|---|---|---|---|---|---|
| **off (defecto)** | sin límite | — | — | — | — |
| quiet | 2 | 4 | 1 | 0.5 | 3 |
| balanced | 5 | 10 | 2 | 0.2 | 3 |
| aggressive | 20 | 40 | 4 | 0.1 | 2 |

Implicaciones para umbrales (por víctima, tasa sostenida):
- quiet ≈ **120 req/min/host**, balanced ≈ **300/min**, aggressive ≈ **1.200/min**, off = **sin tope**.
- Baseline medida del entorno: el server más castigado por bots globales ≈ 4,7 eventos/min (282/hora). Cualquier umbral V estádecenas de veces por encima de ese ruido.
- Firma de reintento (código): backoff SOLO en GET/HEAD/OPTIONS tras **429/503** (`egress.go` Perfil.MaxRetries) → ver V3.
- Firma del probe `enrich` (`enrich/enrich.go:238-259`): GET corto, no lee más de 1 MiB, cierra tras extraer `<title>` → conexiones de vida muy corta con pocos bytes devueltos (misma firma "probe ≤1 byte" que ya vimos en la VPN).

---

## 2. Reglas M — system-side (MDE / Windows + Linux)

> Cubren exactamente la lista "Identifying ARTEX system activity" del artículo. Todas sobre `DeviceProcessEvents` / `DeviceFileEvents` / `DeviceNetworkEvents`.

### M1 · Servidor web engendrando shell【crítica】
**Severity: High. Schedule: cada 5 min, lookback 5 min (edad de datos MDE ~15 min).** Entidad: DeviceId.

```kusto
let webProcs = dynamic(["w3wp.exe","php.exe","php-cgi.exe","php-fpm","php-fpm7","php-fpm8","httpd","apache2","nginx","java","tomcat","wildfly","jetty","uwsgi","gunicorn"]);
let shells = dynamic(["cmd.exe","powershell.exe","pwsh.exe","sh","bash","dash","zsh","ksh","ash","python","python3","perl"]);
DeviceProcessEvents
| where Timestamp > ago(10m)
| where InitiatingProcessFileName in~ (webProcs) or InitiatingProcessParentFileName in~ (webProcs)
| where FileName in~ (shells)
| project Timestamp, DeviceName, FileName, ProcessCommandLine,
          ParentWeb = InitiatingProcessFileName, ParentCmd = InitiatingProcessCommandLine
```

**FP esperados:** tareas PHP CLI legítimas (cron `php-fpm` raramente spawnea shells `sh` directamente; `java` puede con Jenkins pipelines → excluir DeviceName de build servers si aplica). En LinuxASSES normalizar con whitelist documentada antes de activar en block.

### M2 · Creación/modificación de web shell【crítica】
**Severity: Critical. Schedule: cada 5 min, lookback 15 min.**

```kusto
let webProcs = dynamic(["w3wp.exe","php.exe","php-cgi.exe","php-fpm","httpd","apache2","nginx","java","tomcat"]);
let dbProcs  = dynamic(["mysqld","mariadbd","postgres","postmaster"]);
let webRoots = dynamic(["/var/www","/usr/share/nginx","/srv/http","/srv/www","htdocs","public_html","wwwroot","webapps","cgi-bin","inetpub"]);
DeviceFileEvents
| where Timestamp > ago(15m)
| where ActionType in ("FileCreated","FileModified","FileRenamed")
| where FileName matches regex "(?i)\\.(php|phtml|php[0-9]?|jsp|jspx|asp|aspx|ashx|war)$"
| where FolderPath has_any (webRoots)
| where InitiatingProcessFileName in~ (webProcs) or InitiatingProcessFileName in~ (dbProcs)
| project Timestamp, DeviceName, FileName, FolderPath, ActionType, Initiator = InitiatingProcessFileName,
          InitiatorCmd = InitiatingProcessCommandLine
```

**El truco del artículo también cubierto:** proceso de **base de datos** escribiendo un script en directorio web (mysqld `INTO OUTFILE` / general_log apuntando a webroot) — la rama `dbProcs` es altísima señal, casi cero FP. Un `FileCreated` de script por parte de un proc DB debe pagear directamente.

### M3 · Web shells efímeros con nombres incrementales【firma ARTEX-pura】
El artículo: "varios web shells de vida corta con nombres incrementales, cada uno ejecutando un comando distinto, mientras el agente corrige errores". **Severity: High. Schedule: cada 15 min, lookback 1 h.**

```kusto
let webRoots = dynamic(["/var/www","/usr/share/nginx","/srv/http","htdocs","public_html","wwwroot","webapps","cgi-bin","inetpub"]);
DeviceFileEvents
| where Timestamp > ago(1h)
| where ActionType in ("FileCreated","FileRenamed")
| where FileName matches regex "(?i)\\.(php|phtml|jsp|jspx|asp|aspx|ashx)$"
| where FolderPath has_any (webRoots)
| summarize Nuevos = count(), Nombres = make_set(FileName, 12), Primer = min(Timestamp), Ultimo = max(Timestamp)
    by DeviceName, FolderPath, bin10 = bin(Timestamp, 10m)
| where Nuevos >= 3
```

**Nota discriminatoria extra (código):** ARTEX ejecuta y borra — añadir como censo post-hoc correlacion M2 con `FileDeleted` del mismo archivo a <30 min (los deploy legítimos no borran el script recién creado en segundos).

### M4 · Lecturas rápidas de secretos y credenciales cloud【crítica】
"Rapid reads de /etc/shadow, .env, claves privadas, credenciales cloud, ráfagas de extracción de BD" (artículo). **Severity: High. Schedule: 5 min/5 min.**

```kusto
DeviceProcessEvents
| where Timestamp > ago(10m)
| where ProcessCommandLine has_any ("/etc/shadow","/.env","id_rsa","authorized_keys",".aws/credentials",".ssh/",".kube/config",
                                    "secrets.","NTDS.dit","unattend.xml","SAM","web.config","wp-config",".pgpass",".netrc")
| summarize Lecturas = count(), Cmds = make_set(ProcessCommandLine, 8), Primer = min(Timestamp)
    by DeviceName, Initiator = InitiatingProcessFileName
| where Initiator in~ ("sh","bash","cmd.exe","python3","php","java","nc","curl","find","cat","grep","cp","tar") or Lecturas >= 3
```

**FP esperados:** backups/deploys legítimos leen config → exigir el burst (>=3 en 10 min) o iniciador shell. Reducir techo: un humano sysadmin lee 1–2; ARTEX rastxa decenas → el `>= 3` es conservador, calibrar según entorno.

### M5 · Descarga y ejecución en cadena (RAT/dropper)【crítica】
"ARTEX usa certutil, curl, wget, netcat para lanzar web shells y RATs" + "curl con URLs rotativas de webhook.site". **Severity: Critical. Schedule: 5 min/15 min.**

```kusto
// 5a. Pipe de red a shell (el clásico curl|sh y variantes)
DeviceProcessEvents
| where Timestamp > ago(15m)
| where ProcessCommandLine matches regex "(?i)(curl|wget)[^|]{0,200}\\|\\s*(ba)?sh(\\s|$)"
    or ProcessCommandLine matches regex "(?i)(base64\\s+-d|openssl\\s+enc|certutil.*(urlcache|decode))[^|]{0,200}\\|\\s*(ba)?sh"
| project Timestamp, DeviceName, ProcessCommandLine, Initiator = InitiatingProcessFileName

// 5b. Inspector del proceso completo: hijo de servidor web o de webshell recién creada
| where Initiator in~ (dynamic(["w3wp.exe","php-fpm","php","httpd","apache2","nginx","java"]))
```

```kusto
// 5c. Outbound desde shell hacia muelles de entrega/retorno
DeviceNetworkEvents
| where Timestamp > ago(15m)
| where InitiatingProcessFileName in~ (dynamic(["sh","bash","nc","ncat","python3","curl","wget","php"]))
| where RemoteUrl has_any ("webhook.site","webhook.app","transfer.sh","0x0.st","oshi.at","temp.sh","paste.ee",
                           "anonfiles.com","file.io","xip.io","requestbin")
   or RemotePortNumber in (4444,1337,5555,9001,9002)
| project Timestamp, DeviceName, RemoteUrl, RemoteIP, RemotePortNumber, Initiator = InitiatingProcessFileName
```

**5c FP:** `nc` interno para checks propios → excluir IPs de rango interno (`RemoteIP !in ("10.","192.168.","172.",...)` con ancla). Puertos 4444/1337: casi exclusivos de pentesting/payload.

### M6 · Vigilancia de las alertas nativas de Microsoft sobre ARTEX
El artículo lista `Behavior:Win64/ArtexAI` (Defender AV) + ~40 alertas MDE. Puente hacia Sentinel:

```kusto
SecurityAlert
| where TimeGenerated > ago(24h)
| where AlertName has "Artex"
    or AlertName has "Web Server compromise"
    or (AlertName has_any ("Suspicious shell execution from PHP application","Possible reverse shell","Possible Kerberoasting") 
        and ProductName == "Microsoft Defender")
| summarize Alertas = count(), Nombres = make_set(AlertName, 10) by ProductName, bin(TimeGenerated,1h)
```

---

## 3. Reglas V — ráfagas a velocidad de máquina (operativas HOY, sin MDE)

> El artículo: *"la señal más fiable y duradera es conductual: ráfagas a velocidad de máquina con variación/reintento de técnicas"*. Aplicado a la telemetría real (SNAT: agrupar **por víctima**, nunca solo por atacante).

### V1 · Velocidad y entropía de paths por víctima 【sucesora de R2 con calibración del código】
**Severity: High. Schedule: cada 15 min, lookback 15 min.** Entidad: ServerIP.

```kusto
let netscaler = dynamic(["<NETSCALER_IP_1>", "<NETSCALER_IP_2>"]);
CommonSecurityLog
| where TimeGenerated > ago(15m)
| where SourceIP in (netscaler) and isnotempty(RequestURL)
| extend path = tostring(parse_url(strcat("http://", RequestURL)).Path)
| summarize Hits = count(), Paths = dcount(path)
    by ServerIP = DestinationIP, Bin = bin(TimeGenerated, 5m)
| where Hits >= 250 or Paths >= 60   // quiet ARTEX=600/5min; bots globales medidos ≈ 23/5min
```

**Calibración previa obligatoria (1 vez):** medir p95 actual por víctima y fijar el umbral a ≥50× p95 — nunca crear R2/V1 sin la baseline:

```kusto
CommonSecurityLog
| where TimeGenerated > ago(7d)
| where SourceIP in ("<NETSCALER_IP_1>", "<NETSCALER_IP_2>") and isnotempty(RequestURL)
| summarize Hits = count() by DestinationIP, bin(TimeGenerated, 5m)
| summarize p95 = percentile(Hits, 95), max10 = max(Hits) by DestinationIP
```

### V2 · Variación de técnica en familia (4+ vectores simultáneos)【firma agéntica】
Un humano prueba 1–2 vectores; ARTEX itera **familias enteras** en minutos. **Severity: High. Schedule: 30 min/30 min.**

```kusto
let netscaler = dynamic(["<NETSCALER_IP_1>", "<NETSCALER_IP_2>"]);
CommonSecurityLog
| where TimeGenerated > ago(30m)
| where SourceIP in (netscaler) and isnotempty(RequestURL)
| where RequestURL !contains "45.15."            // bloque público propio, siempre excluir (lección sesión)
| extend fam = case(
    RequestURL has_any ("eval-stdin.php","htmLawedTest.php","GetPhpInfo.php","manager/html","/solr/","/druid/","jenkins","/console/","phpmyadmin","actuator"), "known-exploit",
    RequestURL has_any ("union","select","' or 1","sleep(","benchmark(","order by"), "sqli",
    RequestURL has_any ("../","..\\","%2e%2e","web-inf",".aws/credentials"), "traversal",
    RequestURL matches regex "(?i)(\\.php|\\.asp|\\.jsp|\\.cgi)$|\\?(.*\\=)(php|cmd|exec|run)", "script-param",
    RequestURL has_any (".git/",".svn/",".env","backup",".sql","dump"), "sensitive-file",
    "otro")
| summarize Hits = count(), Familias = dcount(fam), Vectores = make_set(fam, 8)
    by ServerIP = DestinationIP, Bin = bin(TimeGenerated, 30m)
| where Familias >= 3 and Hits >= 40
```

**Ajuste:** el `case()` debe reutilizar el censo real de paths de herramienta (fase 1.4 de la sesión KQL) para las firmas locales; las familias de arriba son las universales.

### V3 · Reintentos tras 429/503 (firma del governor)【opcional — verificar primero】
Solo si el CEF PAN trae código de estado HTTP (verificar antes: `CommonSecurityLog | where TimeGenerated > ago(1d) | summarize by DeviceEventClassID | take 20` — ver si mapea el status). Si existe:

```kusto
// Reintento idéntico tras 429/503 en <60 s: humanos no reintentan, ARTEX sí (backoff del código)
CommonSecurityLog
| where TimeGenerated > ago(15m)
| where SourceIP in ("<NETSCALER_IP_1>", "<NETSCALER_IP_2>")
| where isnotempty(RequestURL) and tostring(DeviceEventClassID) in ("429","503")
| extend path = tostring(parse_url(strcat("http://", RequestURL)).Path)
| summarize Intentos = count(), Primer = min(TimeGenerated) by ServerIP = DestinationIP, path
| where Intentos >= 3
```

### V4 · Spray VPN a velocidad máquina → CONSTRUCCIÓN DE R6 (pendiente de la sesión)
Diseño acordado en la sesión (fase 2.3), aquí concretado. **Paso 1 — censo del formato del mensaje aaad:**

```kusto
Syslog
| where TimeGenerated > ago(4h)
| where Computer startswith "sa0" and SyslogMessage has "aaad"
| take 50
```

**Paso 2 — regla (ajustar regex al formato exacto del censo):**

```kusto
let vipVpn = "<VIP_VSERVER_VPN>";
Syslog
| where TimeGenerated > ago(10m)
| where Computer startswith "sa0" and SyslogMessage has "aaad"
| where SyslogMessage has_any ("FAIL","fail","error","invalid")     // confirmar palabra exacta en censo
| extend SrcIP  = extract(@"Source ([0-9]{1,3}(\.[0-9]{1,3}){3}):", 1, SyslogMessage),
         Context = extract(@"Context ([^,]+)", 1, SyslogMessage)
| where isnotempty(SrcIP) and not(SrcIP startswith "45.15.")
| summarize Intentos = count(), Usuarios = dcount(Context), Muestra = make_set(Context, 5)
    by SrcIP, Bin = bin(TimeGenerated, 10m)
| where Intentos >= 10 or Usuarios >= 5        // spray de máquina (hydra/ARTEX): humanos no fallan 10 en 10 min
```

**Exclusiones:** `45.15.50.138` (health-check propio) y bloque `45.15.` con ancla. Calibrar con la ventana base (hoy el canal "responde limpio").

### V5 · Reanudación tras contención (multi-canal simultáneo)
El artículo: "2–3 cadenas de ataque activas a la vez y renovadas por caminos nuevos tras la contención". No es regla nueva: es **correlación** — V2 con `Familias >= 3` en victimas donde hubo incidente <48 h, y reuso del patrón R7 (retest de fingerprint tras gap) como detector de "el agente volvió". Crear como lógica de incidente en el runbook, no como analytics rule adicional.

---

## 4. Cobertura resultante vs. artículo y FP globales

| Señal del artículo (25-nov-2026) | Regla | Canal |
|---|---|---|
| Webserver empieza sh/bash/cmd/PowerShell | M1 | DeviceProcessEvents |
| Web shells nuevos/modificados en directorios web (incl. truco BD→webroot) | M2 | DeviceFileEvents |
| Shells efímeros con nombres incrementales | M3 | DeviceFileEvents |
| Lecturas rápidas de /etc/shadow, .env, claves, creds cloud | M4 | DeviceProcessEvents |
| Descarga+ejecución (curl/wget/certutil, webhook.site) | M5a–c | DeviceProcess/NetworkEvents |
| Alertas nativas MS (Behavior:Win64/ArtexAI etc.) — puente | M6 | SecurityAlert |
| Ráfagas a velocidad de máquina + variación de técnicas | V1, V2 | CommonSecurityLog (por víctima) |
| Reintentos adaptativos (429/503) | V3 | CommonSecurityLog (condicional a status en CEF) |
| Spray/credential attacks a máquina contra VPN | V4 (=R6) | Syslog sa0xxx |
| Reanudación tras contención | V5 | lógica de incidente (R7) |

**Firmas del código NO explotables aún en este entorno (recuerdo del hueco estructural):**
- UAs `artex-enrich/*`, `norma/*` (web-fetch propio), `ARTEX-Assessment/1.0` (probe del enrich — `config/task_user_agents.go:15`, aplicado en `enrich/enrich.go:247`), `artex-update-check` (`server/update_check.go:69`) → **sin logging de UA/IP real en la capa web**, siguen bloqueadas hasta abrir las puertas A/B/C ya acordadas ( PAN Header Logging con XFF+UA, AMA en servers web, o responder policy "sensor" en NetScaler). En cuanto A/B/C caiga: crear `watchlist UA` + regla R-UA por las cuatro cadenas con `startswith_cs`.

**FP globales a whiteliistear antes de poner en producción:** deploys (ventanas de publicación → M2/M3), build servers (Java pipelines → M1), backups/migrations (M4), monitoring interno con nc (M5c), health-checks propios (V4, 45.15.50.138).

**Validación pendiente (próxima sesión de workspace):** ingest MDE (bloque 0), status codes en CEF (V3), formato aaad (V4), y ejecución de las baselines de calibración de V1/V2.
