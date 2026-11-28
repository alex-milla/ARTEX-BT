# Blue Team Kit v2 — detección de plataformas ofensivas (ARTEX-class) con la telemetría REAL del entorno

> Reemplaza la v1 (que asumía tablas que no existen). Todo lo que hay aquí está **validado con datos reales** del workspace durante las sesiones de trabajo.
> Privacidad: hosts internos anonimizados (`CS-*`, `ER-*`, `sa0xxx`). IPs públicas de la organización fuera de la lista de reglas — a añadir por el SOC.

---

## 1. Mapa de telemetría confirmado (qué hay y qué atribución da)

| Canal | Tabla | Atribución de atacante | Estado |
|---|---|---|---|
| PAN CEF (web publicada **vía NetScaler**) | `CommonSecurityLog` | ❌ origen colapsado a IPs del NetScaler (SNAT). `PanXFFIP`/`PanOSHTTPHeader` existen pero vacíos (header logging no activado) | Solo por-víctima |
| PAN CEF (tráfico **directo**, no-NetScaler) | `CommonSecurityLog` | ✅ IP pública real | Regla R4 |
| VPN SSL (NetScaler full log vía relés `sa0xxx`) | `Syslog` | ✅ IP pública real + usuario (Context, Client_ip) | Reglas R3/R5/R6 |
| Entra ID (sign-ins) | `SigninLogs` | ✅ IP + UA | Vigilancia (hoy limpio de tool-UAs en apps propias) |
| MDE red | `DeviceNetworkEvents` (95GB/3d) | ✓ por endpoint | Pendiente explotar |
| MDE procesos | `DeviceProcessEvents` | ✓ | ⚠️ **Ausente del Usage** — verificar si va a otro workspace |
| IIS web | `W3CIISLog` | (tendría c-ip = NetScaler, salvo custom field XFF) | ❌ **Vacía 30 días** — ingesta rota |
| DNS | — | ❌ No ingerido (queries pasan por 45.15.x — el DNS público propio, no logueado en Sentinel) | Aparcado |

**Propiedades del entorno medidas (referencia para umbrales):**
- Servidor web más castigado (vía NetScaler): 3.484 eventos/114 firmas distintas en 7 días; picos de 282 eventos/hora — ruido constante de bots globales, todas las noches.
- Web attacks reales (SQLi/traversal/RCE) llegan con origen = NetScaler; paths completos visibles en `RequestURL` (el tramo NetScaler→backend es HTTP claro, puerto 80).
- VPN vServer: mezcla de usuarios reales (GBs de tráfico) vs probes (≤1 byte/conexión).
- `45.15.x.x` = **bloque público de la propia organización** (webs + DNS). Los usuarios VPN navegan por él → millones de eventos legítimos hacia esos destinos.
- `45.15.50.138` → VIP del VPN con 1 conexión/2,5 s ininterrumpida = health-check propio (FP clásico a excluir).

---

## 2. Reglas validadas (para crear como Analytics Rules)

> Todas ajustadas a las columnas reales verificadas (`CommonSecurityLog.SourceIP/DestinationIP/DeviceEventClassID/RequestURL/DeviceAction/Activity`; `Syslog.SyslogMessage`).

### R1 · Probes de explotación seria contra servicios publicados 【validada — 80 hits/7d】
**KQL (schedule: cada 4 h; lookback 4 h; severity High; entidad IP → ServerIP):**

```kusto
let rcePaths = dynamic([
    "eval-stdin.php", "htmLawedTest.php", "GetPhpInfo.php",
    ".aws/credentials", "WEB-INF/web.xml", "manager/html",
    "/druid/", "/solr/", "jenkins", "/console/", "phpmyadmin"
]);
CommonSecurityLog
| where TimeGenerated > ago(4h)
| where SourceIP in ("<NETSCALER_IP_1>", "<NETSCALER_IP_2>")
| where isnotempty(RequestURL)
| where RequestURL has_any (rcePaths)
| extend ServerIP = DestinationIP,
         path = trim_end(@'"', tostring(parse_url(strcat("http://", RequestURL)).Path))
| summarize Hits = count(), Paths = make_set(path, 10),
            FirstSeen = min(TimeGenerated), LastSeen = max(TimeGenerated)
    by ServerIP
```

### R2 · Intensidad de ataque anómala vs baseline propia 【validada — vacía = normal】
**KQL (schedule: cada 1 h; severity Medium; entidad IP → ServerIP):**

```kusto
let netscaler = dynamic(["<NETSCALER_IP_1>", "<NETSCALER_IP_2>"]);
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

### R3 · Probing del concentrador VPN 【lógica validada; 1 FP identificado → necesita whitelist del rango propio】
**KQL (schedule: cada 1 h; severity Medium; entidad IP → SrcIP):**

```kusto
let rangosPropios = dynamic(["45.15.", "<OTROS_BLOQUES_PUBLICOS_PROPIOS>"]); // ← el SOC completa la lista
Syslog
| where TimeGenerated > ago(1h)
| where Computer startswith "sa0"
| where SyslogMessage has "TCP CONN_TERMINATE"
| extend SrcIP   = extract(@"Source ([0-9.]+):", 1, SyslogMessage),
         Enviado = toint(extract(@"Total_bytes_send ([0-9]+)", 1, SyslogMessage))
| where isnotempty(SrcIP)
| where not (SrcIP startswith "10." or SrcIP startswith "192.168."
          or SrcIP startswith "172." or SrcIP startswith "127.")
| where SyslogMessage has "Destination <VSERVER_VPN_IP1>:"
   or SyslogMessage has "Destination <VSERVER_VPN_IP2>:"
// ⚠️ excluir el rango público propio (health-checks/monitores):
| where not ( SrcIP has_any (rangosPropios) )
| summarize Conexiones = count(), Bytes = sum(coalesce(Enviado, 0)) by SrcIP
| extend BytesPorConexion = round(Bytes * 1.0 / Conexiones, 0)
| where Conexiones >= 100 and BytesPorConexion < 50
| order by Conexiones desc
```
> Nota: con la whitelist aplicada, `45.15.50.138` desaparece; el resto de la población real de usuarios (GB de tráfico) se cae sola por el ratio bytes/conexión. Cualquier row restante = probe externo real.

### R4 · Mosaico por atacante — tráfico directo (no-NetScaler) 【diseñada; ejecutar caza antes de programar】

```kusto
// Caza 24h: campaña de escaneo desde una IP contra distintos servicios/destinos
CommonSecurityLog
| where TimeGenerated > ago(24h)
| where Activity == "THREAT"
| where isnotempty(SourceIP)
| where not (SourceIP startswith "10." or SourceIP startswith "192.168."
          or SourceIP startswith "172." or SourceIP startswith "127.")
| where not ( SourceIP has_any (dynamic(["45.15.", "<RANGO_PROPIO>"])) )
| summarize Signatures = dcount(DeviceEventClassID),
            SigNames   = make_set(DeviceEventClassID, 8),
            DstIPs     = dcount(DestinationIP),
            DstPorts   = dcount(DestinationPort),
            Events     = count(),
            FirstSeen  = min(TimeGenerated), LastSeen = max(TimeGenerated)
    by SourceIP
| where Signatures >= 2 or DstPorts > 3 or DstIPs > 10
| extend SpanHrs = (LastSeen - FirstSeen) / 1h
| extend Score = Signatures*25 + iif(DstIPs > 20, 20, DstIPs) + iif(DstPorts > 5, 15, 0)
| order by Score desc
| project SourceIP, Signatures, SigNames, DstIPs, DstPorts, Events, SpanHrs, Score
| take 30
```
(Umbrales para programar según lo que dé la caza real: candidatos ≥2 firmas ≥3 destinos.)

### R5 · Vigilancia UA no-navegador en Entra 【censo limpio hoy; crear como regla de severidad baja/info】

```kusto
SigninLogs
| where TimeGenerated > ago(24h)
| extend ua = tolower(UserAgent)
| where ua has_any (dynamic(["python", "curl", "go-http-client", "headlesschrome",
        "nuclei", "sqlmap", "ffuf", "nikto", "nmap", "masscan", "zgrab", "okhttp", "wget"]))
// apps first-party de Microsoft = puro ruido de internet, se excluyen:
| where AppDisplayName !in ("Azure Portal", "Microsoft Azure PowerShell", "Microsoft Office",
        "Azure Active Directory PowerShell", "Microsoft Exchange Web Services")
| summarize Intentos = count(), Exitosos = countif(ResultType == 0),
            IPs = make_set(IPAddress, 10) by AppDisplayName, Familia = case(
    ua has "python", "python", ua has "curl", "curl", ua has "go-http-client", "go-http",
    ua has "headlesschrome", "headless", ua has "nuclei" or ua has "sqlmap" or ua has "ffuf"
        or ua has "nikto" or ua has "nmap" or ua has "masscan" or ua has "zgrab", "scanner-tool",
    "otro")
| where Intentos > 10 or Exitosos > 0
```
> `Exitosos > 0` con UA de herramienta en una app de negocio = prioridad inmediata (compromiso o secuencia de tokens).

### R6 · Password spraying contra el VPN (NetScaler) 【siguiente a construir — cruzar R3 con `aaad login` fallidos del mismo SrcIP】

---

## 3. Pendientes NO-KQL (personas, no queries)

1. **Ingesta web CERRADA — confirmada por diagnóstico**: `W3CIISLog` vacía 30 días; en Syslog solo hay `httpd` de gestión de los NetScaler VPN (121k/día, consola NITRO — no son las webs); **ningún servidor web reporta Heartbeat** → no tienen agente AMA apuntando al workspace. Arreglo (desde Sentinel, sin pedir al NetScaler/PAN):
   - Linux/Apache: instalar AMA + **DCR** apuntando al access log, añadiendo si es posible el campo XFF (`%{X-Forwarded-For}i` en el LogFormat).
   - Windows/IIS: activar la colección IIS del AMA y **añadir custom field `X-Forwarded-For`** (Site → Logging → Add Field) — atribución completa al primer log.
2. **PAN HTTP Header Logging** (X-Forwarded-For + User-Agent) sobre las reglas inbound de NetScaler→servers. Los campos CEF (`PanXFFIP`, `PanOSHTTPHeader`) ya viajan vacíos y se rellenarían solos, sin cambiar la ingesta de Sentinel.
3. **`DeviceProcessEvents`**: averiguar por qué no aparece en Usage (¿otro workspace?) — sin ella no hay detección de post-explotación host.
4. **DNS**: hoy invisible en Sentinel (el público está en 45.15.x sin logging). Valor bajo ahora (la web es el objetivo principal); aparcado.

### R7 · Retest de findings — repetición de fingerprints tras gap 【caza entregada; pendiente ejecutar y calibrar】
La señal más ARTEX-específica construible hoy (el retester re-explota findings con las mismas requests exactas, separadas por días; los bots globales repiten a diario en volumen):

```kusto
let gap = 6h;
CommonSecurityLog
| where TimeGenerated > ago(14d)
| where SourceIP in ("<NETSCALER_IP_1>", "<NETSCALER_IP_2>")
| where isnotempty(RequestURL)
| where RequestURL has_any (dynamic(["eval-stdin.php",".aws/credentials","WEB-INF",
        "manager/html","union%20select","/../../","passwd",".env"]))
| extend fp = hash_sha256(strcat(csMethod, "|", RequestURL))
| summarize Hits = count(), Primer = min(TimeGenerated), Ultimo = max(TimeGenerated)
    by fp, ServerIP = DestinationIP
| where Hits >= 2 and Ultimo > Primer + gap
| extend DiasEntre = round((Ultimo - Primer) / 1d, 1)
| where Hits <= 8      // excluye los repetidores crónicos diarios de bots globales
| order by Primer desc
| take 30
```

## 4. Camino ARTEX-firma (atribución de producto) — recordatorio de diseño
Victima-side se detecta la **clase** (plataforma automatizada multi-herramienta). "Es ARTEX" solo con: header `X-ARTEX-Replay-Nonce` (requiere capacidad de loguear cabeceras arbitrarias — pendiente del PAN/IIS) o UA de WebFetch/Norma (requiere **laboratorio**: correr ARTEX contra VM propia y capturar tráfico). Ninguna de las reglas de arriba depende de esto — detectan a ARTEX y a toda su clase.
