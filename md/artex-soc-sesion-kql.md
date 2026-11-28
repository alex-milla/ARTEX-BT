# ARTEX — Sesión de hunting SOC/Sentinel: KQL ejecutadas, resultados y conclusiones

> **Qué es este documento:** registro operativo de la sesión de detecciones (Blue Team) sobre el workspace real, en paralelo a la documentación de análisis de ARTEX (`artex-analisis-ingenieria-inversa.md`), el mapeo (`artex-defender-sentinel-mapeo-deteccion.md`) y el kit de reglas (`artex-blue-team-kit.md`). Cada KQL lleva su resultado y su conclusión.
> **Privacidad:** hostnames internos anonimizados (`CS-*`, `ER-*`, `sa0xxx`). Las reglas finales usan placeholders para ips/valores que el SOC debe confirmar.

---

## FASE 0 — Inventario de telemetría (qué hay de verdad en el workspace)

### 0.1 — ¿Hay logs IIS?
```kusto
W3CIISLog
| summarize Rows=count(), LastSeen=max(TimeGenerated), Servers=dcount(Computer)
    by bin(TimeGenerated, 1d)
| order by TimeGenerated desc
| take 14
```
**Resultado:** vacío ≥30 días. `getschema` funciona, pero la tabla no recibe datos (el conector IIS/AMA está roto o los servidores no tienen agente apuntando al workspace).
**Conclusión:** sin ingesta web propia → cualquier detección HTTP víctima-side depende del PAN/NetScaler.

**Columnas confirmadas de W3CIISLog** (por si se arregla la ingesta): `cIP, csUserAgent, csUserName, csCookie, csUriStem, csUriQuery, csMethod, scStatus (string), sSiteName, TimeTaken` (+ enriquecimiento TI: `MaliciousIP, IndicatorThreatType`...).

### 0.2 — Fuentes con ingestión real (tabla `Usage`)
```kusto
Usage
| where TimeGenerated > ago(3d)
| summarize IngestGB = sum(Quantity), LastSeen = max(TimeGenerated) by DataType
| order by IngestGB desc
| take 50
```
**Resultado relevante:** `DeviceNetworkEvents` 95GB/3d · `Syslog` 55GB/3d · `CommonSecurityLog` 1,4GB/3d · `SigninLogs` · `DeviceProcessEvents` **AUSENTE** (pendiente investigar si va a otro workspace).
**Conclusión:** el perímetro (PAN-OS por CEF) y MDE-red son las fuentes vivas con datos.

### 0.3 — ¿Qué dispositivo manda CEF?
```kusto
CommonSecurityLog
| where TimeGenerated > ago(24h)
| summarize Rows = count() by DeviceVendor, DeviceProduct, DeviceEventClassID
| order by Rows desc
| take 30
```
**Resultado:** Palo Alto PAN-OS (PA-5410/5220 x2 pares). Threats+URL filtering+proxy+vpn+auth. Detectores propios de scanner ya disparando: SIPVicious, ZGrab, Metasploit VxWorks, HTTP Directory Traversal, `10004 Suspicious User-Agent Strings Detection`.

### 0.4 — ¿Viene el User-Agent en el CEF?
```kusto
CommonSecurityLog
| where TimeGenerated > ago(24h)
| where isnotempty(RequestClientApplication)
| take 20
```
**Resultado:** vacío. `PanXFFIP` y `PanOSHTTPHeader` existen en `AdditionalExtensions` pero **van vacíos** (HTTP Header Logging no activado).

### 0.5 — Syslog: quién reporta (los 55GB)
```kusto
Syslog
| where TimeGenerated > ago(24h)
| summarize Rows = count(), LastSeen = max(TimeGenerated) by Computer, ProcessName
| order by Rows desc
| take 40
```
**Resultado:** relés `sa0128/0129` (20M/día ← logs completos del NetScaler VPN) · los NetScaler `CS-*/ER-*` (AAA, RESPONDER, GUI/CLI/API, httpd de gestión, nsaaad, sshd) · firewalls PA · un Linux (su1106). **Ningún access log de servidores web.**
Verificación posterior:
```kusto
Syslog
| where TimeGenerated > ago(24h)
| where ProcessName in~ ("apache","apache2","httpd","nginx") or SyslogMessage contains "HTTP/1.1\""
| summarize Filas = count(), Equipos = make_set(Computer, 20) by ProcessName
```
**Resultado:** `httpd` 121k/día pero solo de `ER-VPNSSL/CS-VPNSSL` (consola NITRO de gestión). Y Heartbeat: **ningún servidor web reporta**. La capa web propia queda sin telemetría.

---

## FASE 1 — Ataques contra las webs publicadas (PAN vía NetScaler)

### 1.1 — Dirección de los eventos de escáner
```kusto
CommonSecurityLog
| where TimeGenerated > ago(24h)
| where DeviceEventClassID has_any ("SIPVicious","ZGrab","Metasploit","Portmapper",
                                    "HTTP Directory Traversal","DOMAIN_BLACKLIST")
| project TimeGenerated, SourceIP, SourcePort, DestinationIP, DestinationPort,
          DeviceAction, ApplicationProtocol, Activity, DeviceName
| take 25
```
**Resultado:** tráfico directo inbound con IP pública real (ej.: barrido SIP de una IP contra toda la subred pública, puerto 5060, drop) **Y** eventos con origen 192.168.168.10/192.168.175.10 (**NetScaler SNAT**: los ataques web colapsan en 2 IPs origen, sin IP real del atacante).

### 1.2 — Superficie atacada por servidor víctima (7 días)
```kusto
CommonSecurityLog
| where TimeGenerated > ago(7d)
| where SourceIP in ("<NETSCALER_SR_VALIDACION>", "<NETSCALER_1>", "<NETSCALER_2>")
| summarize Events = count(), DistinctSigs = dcount(DeviceEventClassID),
        DistinctDays = dcount(bin(TimeGenerated, 1d)), DistinctURLs = dcount(RequestURL)
    by ServerIP = DestinationIP
| order by Events desc
| take 30
```
**Resultado:** servidor principal con 3.484 eventos / **114 firmas distintas** / 1.090 URLs en 7 días; el resto 400-800. Ruido de bots globales todas las noches. Calibración de baseline.

### 1.3 — Ventana horaria (concentración de campaña)
```kusto
let win = 1h;
CommonSecurityLog
| where TimeGenerated > ago(7d)
| where SourceIP in ("<NETSCALER_1>", "<NETSCALER_2>")
| summarize Sigs = dcount(DeviceEventClassID), Events = count(),
        DistinctURLs = dcount(RequestURL), SigSample = make_set(DeviceEventClassID, 5)
    by ServerIP = DestinationIP, bin = bin(TimeGenerated, win)
| where Events > 20 or Sigs >= 5
| order by Events desc
| take 30
```
**Resultado:** picos de 282 eventos/57 firmas/hora. Mezcla típica de bots (SQLi+traversal+passwd+win.ini+XMLRPC+React RCE). Umbral absoluto inviable → anomalía vs baseline.

### 1.4 — Census de paths de herramienta
```kusto
let toolPaths = dynamic([".git/config",".env",".aws/credentials","/actuator","wp-json",
    "xmlrpc.php","wp-login.php","phpunit","/vendor/","cgi-bin",".DS_Store",
    "server-status","jenkins","/solr/","manager/html","phpmyadmin","/etc/passwd","FUZZ"]);
CommonSecurityLog
| where TimeGenerated > ago(7d)
| where SourceIP in ("<NETSCALER_1>", "<NETSCALER_2>")
| where RequestURL has_any (toolPaths)
| extend path = tostring(parse_url(strcat("http://", RequestURL)).Path)
| summarize Events = count(), Servers = dcount(DestinationIP), Days = dcount(bin(TimeGenerated, 1d))
    by path
| order by Events desc
```
**Resultado:** ruido masivo de `.env`/`passwd`/`wp-login` (bots globales) **+ familia de explotación real poco frecuente**: phpunit `eval-stdin.php` (multi-variantes), `.aws/credentials`, `WEB-INF/web.xml`, `manager/html`, `htmLawedTest.php`, `GetPhpInfo.php` → base de la regla R1.

### 1.5 — NetScaler/syslog: el canal RESPONDER
```kusto
Syslog
| where TimeGenerated > ago(24h)
| where ProcessName == "RESPONDER"
| extend IP = extract(@"IP=([0-9.]+)", 1, SyslogMessage),
         Host = extract(@"HOST=([^ ]+)", 1, SyslogMessage)
| summarize Peticiones = count(), IPsDistintas = dcount(IP) by Host
| order by Peticiones desc
```
**Resultado:** mensajes `BOT_LIMIT IP=<ip real> HOST=<web> UA=<user-agent> URL=<path>` (107k/día) cubriendo ~20 webs publicadas. **Único punto donde la capa web muestra IP+UA+URL**.
Validación posterior sin filtro (7 días):
```kusto
Syslog
| where TimeGenerated > ago(7d)
| where ProcessName == "RESPONDER"
| extend UA = extract(@"UA=(.*?) URL=", 1, SyslogMessage),
         IP = extract(@"IP=([0-9.]+)", 1, SyslogMessage)
| extend UAc = substring(UA, 0, 70)
| where isnotempty(UA)
| summarize Eventos = count(), IPsDistintas = dcount(IP) by UAc
| top 20 by Eventos
```
**Resultado final:** SOLO crawlers (bingbot 760k, Googlebot móvil, Amazonbot, GoogleOther). La política BOT_LIMIT solo se dispara con buscadores. **No llevan UAs de atacante** → canal descartado para el mosaico (descarte verificado, no asumido).

---

## FASE 2 — VPN SSL NetScaler (canal sa0xxx: IP pública real)

### 2.1 — Identificación del canal
```kusto
Syslog
| where TimeGenerated > ago(1h)
| where Computer startswith "sa0"
| take 10
| project TimeGenerated, Computer, ProcessName, Facility, SeverityLevel, SyslogMessage
```
**Resultado:** syslog completo del NetScaler VPN reenviado por los relés: `TCP CONN_TERMINATE` (Source/Destination/bytes/timing), `SSLVPN TCPCONNSTAT` (Context usuario@IP real, Client_ip, Nat_ip), `SSLVPN aaad login` (autenticación). **IP pública real en cada evento.**

### 2.2 — Flows externos contra el vServer
```kusto
Syslog
| where TimeGenerated > ago(24h)
| where Computer startswith "sa0"
| where SyslogMessage has "TCP CONN_TERMINATE"
| extend SrcIP = extract(@"Source ([0-9.]+):", 1, SyslogMessage),
         DstIP = extract(@"Destination ([0-9.]+):", 1, SyslogMessage),
         Enviado = toint(extract(@"Total_bytes_send ([0-9]+)", 1, SyslogMessage))
| where isnotempty(SrcIP)
| where not (SrcIP startswith "10." or SrcIP startswith "192.168."
          or SrcIP startswith "172." or SrcIP startswith "127.")
| where DstIP in ("<VIP_VSERVER_VPN>", "<POOL_SNAT_VPN>")
| summarize Conexiones = count(), Bytes = sum(coalesce(Enviado, 0)) by SrcIP
| extend BytesPorConexion = round(Bytes * 1.0 / Conexiones, 0)
| where Conexiones >= 100 and BytesPorConexion < 50
| order by Conexiones desc
```
**Resultado:** 1 sola IP con firma de probe (grupo propio de health-check `45.15.50.138`: 1 con cada 2,5 s). Verificación del "45.15": es **el bloque público de la propia organización** (webs + DNS público a `:53`) — los millones de eventos son usuarios VPN navegando las webs propias.
**Lecciones:** (1) excluir siempre los rangos públicos propios; (2) `has "45.15."` sin ancla = pone en pantalla media tabla (falso positivo de regex — documentado para no repetirlo).

### 2.3 — Pending: spraying VPN (R6)
Cruzar la regla anterior con los `SSLVPN aaad login` fallidos del mismo SrcIP (`... status from aaad: ...`). Diseño acordado, construcción pendiente.

---

## FASE 3 — Entra ID (canal de identidad)

### 3.1 — Censo de UAs no-navegador en sign-ins
```kusto
SigninLogs
| where TimeGenerated > ago(7d)
| extend ua = tolower(UserAgent)
| where ua has_any (dynamic(["python","curl","go-http-client","headlesschrome",
        "nuclei","sqlmap","ffuf","nikto","nmap","masscan","zgrab","okhttp",
        "powershell","wget","azure-toolkit","java"]))
| summarize Eventos = count(), IPsDistintas = dcount(IPAddress), Exitosos = countif(ResultType == 0)
    by AppDisplayName, Familia = case(
        ua has "python-requests" or ua has "python-urllib", "python",
        ua has "curl", "curl", ua has "go-http-client", "go-http",
        ua has "headlesschrome", "headless",
        ua has "nuclei" or ua has "sqlmap" or ua has "ffuf" or ua has "nikto"
            or ua has "nmap" or ua has "masscan" or ua has "zgrab", "scanner-tool",
        "otro")
| order by Eventos desc
```
**Resultado:** `go-http`→Azure Portal (4.849 intentos, 4.635 IPs distintas, **0 éxitos**) = ruido internet contra apps first-party; `python`/`go-http` en PowerShell de Azure = automatización propia. **Ningún tool-UA contra apps de negocio** → canal limpio; regla de vigilancia barata lista.

---

## REGLAS FINALES VALIDADAS EN ESTA SESIÓN (para crear como Analytics Rules)

### R1 — Probes de explotación seria contra webs publicadas 【80 hits/7d verificados】
```kusto
let rcePaths = dynamic([
    "eval-stdin.php", "htmLawedTest.php", "GetPhpInfo.php",
    ".aws/credentials", "WEB-INF/web.xml", "manager/html",
    "/druid/", "/solr/", "jenkins", "/console/", "phpmyadmin"
]);
CommonSecurityLog
| where TimeGenerated > ago(4h)
| where SourceIP in ("<NETSCALER_1>", "<NETSCALER_2>")
| where isnotempty(RequestURL)
| where RequestURL has_any (rcePaths)
| extend ServerIP = DestinationIP,
         path = trim_end(@'"', tostring(parse_url(strcat("http://", RequestURL)).Path))
| summarize Hits = count(), Paths = make_set(path, 10),
            FirstSeen = min(TimeGenerated), LastSeen = max(TimeGenerated)
    by ServerIP
```
*Schedule 4h · Severity High · Entidad IP → ServerIP.*

### R2 — Intensidad de ataque anómala vs baseline propia por servidor 【validada, ventana vacía = normal】
```kusto
let netscaler = dynamic(["<NETSCALER_1>", "<NETSCALER_2>"]);
let hist = CommonSecurityLog
| where TimeGenerated > ago(7d) and TimeGenerated <= ago(1h)
| where SourceIP in (netscaler)
| summarize hourly = count() by ServerIP = DestinationIP, bin = bin(TimeGenerated, 1h);
let baseline = hist | summarize p50 = percentile(hourly, 50), p90 = percentile(hourly, 90) by ServerIP;
CommonSecurityLog
| where TimeGenerated > ago(1h)
| where SourceIP in (netscaler)
| summarize recent = count(), sigs = dcount(DeviceEventClassID) by ServerIP = DestinationIP
| join kind=inner baseline on ServerIP
| where recent > p90 * 2 and recent > 30
| project ServerIP, recent, sigs, p50, p90, AnomalyFactor = round(recent * 1.0 / p90, 1)
| order by AnomalyFactor desc
```
*Schedule 1h · Severity Medium.*

### R3 — Probing del concentrador VPN 【validada; requiere whitelist de rangos públicos propios】
```kusto
let rangosPropios = dynamic(["45.15.", "<OTROS_BLOQUES_PUBLICOS_ORG>"]);
Syslog
| where TimeGenerated > ago(1h)
| where Computer startswith "sa0"
| where SyslogMessage has "TCP CONN_TERMINATE"
| extend SrcIP = extract(@"Source ([0-9.]+):", 1, SyslogMessage),
         Enviado = toint(extract(@"Total_bytes_send ([0-9]+)", 1, SyslogMessage))
| where isnotempty(SrcIP)
| where not (SrcIP startswith "10." or SrcIP startswith "192.168."
          or SrcIP startswith "172." or SrcIP startswith "127.")
| where not ( SrcIP has_any (rangosPropios) )     // health-checks y monitores propios
| where SyslogMessage has "Destination <VIP_VSERVER_VPN>:"
   or SyslogMessage has "Destination <POOL_SNAT_VPN>:"
| summarize Conexiones = count(), Bytes = sum(coalesce(Enviado, 0)) by SrcIP
| extend BytesPorConexion = round(Bytes * 1.0 / Conexiones, 0)
| where Conexiones >= 100 and BytesPorConexion < 50
| order by Conexiones desc
```
*Schedule 1h · Severity Medium (subir si aparece aaad fallido del mismo SrcIP → R6).*

### R7 — Retest de findings (fingerprint repetida tras gap) 【caza entregada; calibrar antes de programar】
```kusto
let gap = 6h;
CommonSecurityLog
| where TimeGenerated > ago(14d)
| where SourceIP in ("<NETSCALER_1>", "<NETSCALER_2>")
| where isnotempty(RequestURL)
| where RequestURL has_any (dynamic(["eval-stdin.php",".aws/credentials","WEB-INF",
        "manager/html","union%20select","/../../","passwd",".env"]))
| extend fp = hash_sha256(strcat(csMethod, "|", RequestURL))
| summarize Hits = count(), Primer = min(TimeGenerated), Ultimo = max(TimeGenerated)
    by fp, ServerIP = DestinationIP
| where Hits >= 2 and Ultimo > Primer + gap
| extend DiasEntre = round((Ultimo - Primer) / 1d, 1)
| where Hits <= 8      // excluye repetidores crónicos diarios (bots globales)
| order by Primer desc
```

### Pendientes
- **R4** — mosaico por atacante en tráfico **directo** PAN (no-NetScaler; IP real visible). Caza diseñada [ver kit §2-R4]; falta ejecutar sobre 24-48h y fijar umbrales.
- **R5** — vigilancia UAs no-navegador en Entra **excluyendo apps first-party** (Azure Portal, Az PowerShell, Office, AAD PowerShell, EWS): `Exitosos > 0` en app de negocio = prioridad inmediata.
- **R6** — spraying VPN: R3 + `SSLVPN aaad login` fallidos por SrcIP.

---

## VEREDICTO DE COBERTURA ARTEX (con telemetría actual)

| Fase ARTEX | Visible hoy vía | Regla |
|---|---|---|
| Recon pasivo (DNS) | ❌ no hay telemetría DNS | — |
| Probing/escaneo/exploit de webs | PAN (por víctima) | R1, R2, R7 |
| Ataque a servicios directos (VPN/SIP/...) | PAN + syslog NetScaler (IP real) | R3, R4, R6 |
| Credenciales en Entra (spray por UA) | SigninLogs | R5 |
| Credencial web + traversal autenticado (UA) | ❌ sin UA/IP real en capa web | requiere puerta A/B/C |
| Post-explotación host | ❌ DeviceProcessEvents ausente | requiere resolver workspace |

**Hueco estructural (no resoluble por KQL):** la IP pública real del atacante web + su UA. Tres puertas acordadas: (A) PAN HTTP Header Logging XFF+UA [email redactado en kit/sesión], (B) AMA + access logs con XFF en los servers web más atacados (hoy ni Heartbeat tienen), (C) `responder policy` "sensor" en el NetScaler logueando IP+UA+URL de paths sospechosos por el syslog existente.

**Batallas de regex aprendidas (para no repetir):** `has "45.15."` matchea dentro de cualquier IP contenedora; usar siempre ancla `(^|[^0-9.])`; dentro de un `extend` no se puede usar una columna definida en el mismo `extend`; los alias de `summarize` no existen dentro del propio `summarize`.
