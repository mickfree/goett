# goett

Facturación electrónica SUNAT (Perú) en Go.

Genera el XML UBL 2.1, lo firma, lo envía a SUNAT y guarda el CDR. Dos ejecutables:

- **`goettd`**: servicio multiempresa (API REST + cola de envío + PostgreSQL).
- **`goett`**: herramienta de línea de comandos para emitir desde archivos JSON, sin base de datos.

Etapas:

- **Etapa 1:** factura y boleta, firma, `sendBill`, CDR.
- **Etapa 2:** notas de crédito y débito, crédito en cuotas, detracciones, gratuitas, descuentos por ítem,
  exportación, USD, resumen diario de boletas (RC) y comunicación de baja (RA) con `sendSummary` + `getStatus`.
- **Representación impresa:** PDF A4 con código QR (CLI y API).
- **Etapa 3:** servicio `goettd`: API REST, PostgreSQL, cola con reintentos, correlativos automáticos,
  varias empresas, claves de API, credenciales cifradas.
- **Anulaciones y webhooks:** anulación por API (baja RA o resumen diario RC automáticos) y notificaciones
  firmadas al ERP cuando SUNAT responde.

## Requisitos

- Go 1.23+
- Docker (para PostgreSQL)

## Servicio goettd

### Puesta en marcha

```powershell
docker compose up -d                       # PostgreSQL en localhost:5439
go build -o bin\goettd.exe .\cmd\goettd

# Archivo .env (no se sube a git). goettd lo lee automáticamente.
#   GOETT_DB_URL=postgres://goett:goett@localhost:5439/goett?sslmode=disable
#   GOETT_CLAVE_MAESTRA=<salida de: .\bin\goettd.exe clave-maestra>

.\bin\goettd.exe migrar

# Registrar una empresa (en Beta se usan las credenciales públicas y se genera un certificado de prueba)
.\bin\goettd.exe empresa-crear -ruc 20000000001 -razon-social "MI EMPRESA S.A.C." `
    -ubigeo 150101 -departamento LIMA -provincia LIMA -distrito LIMA -direccion "AV. PRUEBA 123"

# Producción: -ambiente produccion -sol-usuario 20XXXXXXXXXUSUARIO -sol-clave ... -cert ruta.pfx -cert-clave ...

.\bin\goettd.exe apikey-crear -ruc 20000000001 -descripcion "ERP ventas"   # muestra la clave UNA sola vez
.\bin\goettd.exe empresa-listar
.\bin\goettd.exe servir -addr :8080 -workers 2     # -modo api | worker | todo
```

**La clave maestra cifra las claves SOL y los certificados guardados.** Si se pierde, hay que volver a registrar las
empresas; si se filtra, cualquiera con acceso a la base de datos puede leer esas credenciales.

### API

Autenticación: `Authorization: Bearer <clave de API>`. Cada clave pertenece a una empresa y solo ve sus comprobantes.

| Método y ruta | Descripción |
|---|---|
| `POST /v1/comprobantes` | Emite un comprobante. Responde **202** con estado `pendiente`; el envío a SUNAT es asíncrono |
| `GET /v1/comprobantes/{id}` | Estado y respuesta de SUNAT |
| `GET /v1/comprobantes?estado=&tipo=&limite=` | Lista (más recientes primero, máx. 200) |
| `GET /v1/comprobantes/{id}/xml` | XML firmado |
| `GET /v1/comprobantes/{id}/cdr` | CDR (ZIP) cuando SUNAT respondió |
| `GET /v1/comprobantes/{id}/pdf` | Representación impresa (PDF A4 con código QR) |
| `POST /v1/comprobantes/{id}/reintentar` | Vuelve a encolar uno en estado `error` |
| `POST /v1/comprobantes/{id}/anular` | Anula un comprobante aceptado. Cuerpo: `{"motivo": "..."}`. Responde **202** con la anulación |
| `GET /v1/anulaciones/{id}` | Estado de una anulación (RA o RC), ticket y respuesta de SUNAT |
| `GET /salud` | Estado del servicio (sin autenticación) |

El cuerpo de `POST` es el mismo JSON de `testdata/casos/`, **sin** `emisor` ni `numero`: el emisor sale de la
empresa de la clave y el número lo asigna el servicio (si vienen, se ignoran).

```bash
curl -X POST localhost:8080/v1/comprobantes \
  -H "Authorization: Bearer gtt_..." \
  -H "Idempotency-Key: pedido-001" \
  -d @testdata/casos/factura-gravada.json
```

- **`Idempotency-Key`** (recomendado): si el ERP reintenta una petición con la misma clave, recibe el comprobante
  ya creado (**200** e `Idempotent-Replayed: true`) en lugar de emitir uno duplicado.
- Datos inválidos: **422** con la lista de errores en `detalles`.

Estados: `pendiente` → `enviando` → `aceptado` | `observado` (aceptado con observaciones) | `rechazado` | `error`
(excepción de SUNAT o intentos agotados; revisar y usar `/reintentar`).

### Anulaciones

`POST /v1/comprobantes/{id}/anular` elige el mecanismo según la serie:

- Facturas y sus notas (series F): **comunicación de baja** (`RA-AAAAMMDD-N`).
- Boletas y sus notas (series B): **resumen diario con estado 3** (`RC-AAAAMMDD-N`).

El worker envía el documento (`sendSummary`), guarda el ticket y consulta `getStatus` cada 10 s hasta tener el CDR.
Estados de la anulación: `pendiente` → `en_proceso` (con ticket) → `aceptado` | `rechazado` | `error`.
En el comprobante, `anulacion.estado` pasa de `solicitada` a `anulado` o `rechazada` (si se rechazó, se puede volver
a solicitar). Solo se anulan comprobantes `aceptado` u `observado`, y no dos veces (**409**).
SUNAT tiene plazos para anular; si se vencen, rechazará la anulación.

### Webhooks

```powershell
.\bin\goettd.exe webhook -ruc 20000000001 -url https://mi-erp.com/goett/webhook   # muestra el secreto UNA vez
.\bin\goettd.exe webhook -ruc 20000000001 -url '""'                               # desactivar
```

goett envía un `POST` JSON cuando hay una respuesta definitiva:

| Evento | Cuándo |
|---|---|
| `comprobante.aceptado` / `comprobante.observado` / `comprobante.rechazado` / `comprobante.error` | Resultado del envío del comprobante |
| `anulacion.aceptada` / `anulacion.rechazada` / `anulacion.error` | Resultado de la anulación |

```json
{ "id": "<id de entrega>", "evento": "comprobante.aceptado", "creado": "...",
  "datos": { "comprobante": { "id": "...", "documento": "F001-4", "estado": "aceptado", "total": "1270.27",
             "sunat": { "codigo": "0", "descripcion": "La Factura numero F001-4, ha sido aceptada" } } } }
```

Encabezados: `X-Goett-Evento`, `X-Goett-Entrega` (id, útil para ignorar duplicados), `X-Goett-Timestamp` y
`X-Goett-Firma: sha256=<hex>`, donde la firma es `HMAC-SHA256(secreto, timestamp + "." + cuerpo)`. El ERP debe
verificarla y responder 2xx; si no, se reintenta con espera creciente (hasta 12 intentos). Las notificaciones se
registran en la misma transacción que el cambio de estado, así que no se pierden si el proceso se cae.

### Cómo funciona

- **Correlativos:** se asignan por empresa, tipo y serie con un bloqueo de fila en PostgreSQL. Emisiones simultáneas
  nunca reciben el mismo número, y si algo falla antes de guardar el número no se consume (sin huecos).
- **XML inmutable:** se genera y firma al emitir; los reintentos reenvían exactamente el mismo XML.
- **Cola:** la tabla `comprobantes` es la cola (`FOR UPDATE SKIP LOCKED`), así que se pueden correr varios workers o
  varias instancias. Las fallas del servicio de SUNAT (red, HTTP 401/5xx) se reintentan con espera creciente
  (30 s, 1 min, 2 min... hasta 30 min, 10 intentos). Los envíos que quedan a medias por una caída vuelven a la cola
  a los 5 minutos.
- **Beta:** en empresas con ambiente `beta` el XML sale con el RUC `20000000001`, el único que acepta Beta.

### Pruebas de integración

```powershell
docker exec goett-postgres psql -U goett -d goett -c "CREATE DATABASE goett_test"
$env:GOETT_TEST_DB_URL = "postgres://goett:goett@localhost:5439/goett_test?sslmode=disable"
go test ./...
```

Sin `GOETT_TEST_DB_URL` las pruebas de base de datos se omiten.

## CLI goett (ambiente Beta)

```powershell
go build -o bin\goett.exe .\cmd\goett

# 1. Certificado autofirmado (solo válido en Beta)
.\bin\goett.exe cert-prueba

# 2. Emitir
.\bin\goett.exe emitir -f testdata\casos\factura-gravada.json
.\bin\goett.exe emitir -f testdata\casos\boleta-gravada.json
.\bin\goett.exe emitir -f testdata\casos\factura-gravada.json -numero 10   # otro número
.\bin\goett.exe emitir -f testdata\casos\factura-gravada.json -no-enviar   # solo generar y firmar
.\bin\goett.exe emitir -f testdata\casos\nota-credito.json

# 3. Resumen diario de boletas (estado 1 adicionar, 3 anular) y comunicación de baja de facturas
.\bin\goett.exe resumen -correlativo 1 testdata\casos\boleta-gravada.json testdata\casos\boleta-2.json
.\bin\goett.exe resumen -estado 3 -correlativo 2 testdata\casos\boleta-2.json
.\bin\goett.exe baja -motivo "ERROR EN DATOS DEL CLIENTE" testdata\casos\factura-gravada.json

# 4. Consultar después un ticket pendiente
.\bin\goett.exe ticket -t NUMERO_TICKET -nombre 20000000001-RC-20261109-1
```

En `salida\` quedan el XML firmado, el PDF, el ZIP enviado y el CDR (`R-*.zip`). El XML y el CDR deben conservarse.

En Beta se usan las credenciales públicas de SUNAT (RUC `20000000001`, usuario `MODDATOS`, clave `moddatos`).
Beta **no valida** la clave SOL ni la cadena del certificado: eso solo se comprueba en producción.

## Producción

```powershell
$env:GOETT_SOL_USUARIO = "20XXXXXXXXXUSUARIO"   # RUC + usuario secundario SOL
$env:GOETT_SOL_CLAVE   = "..."
$env:GOETT_CERT        = "C:\ruta\certificado.pfx"
$env:GOETT_CERT_CLAVE  = "..."
.\bin\goett.exe emitir -f comprobante.json -ambiente produccion
```

**En producción cada comprobante es real** y tiene efectos tributarios.

## Estructura

| Carpeta | Contenido |
|---|---|
| `cmd/goett` | CLI |
| `cmd/goettd` | Servidor y comandos de administración |
| `internal/api` | API REST |
| `internal/servicio` | Emisión: valida, numera, firma y encola |
| `internal/despacho` | Worker que envía la cola a SUNAT con reintentos |
| `internal/almacen` | PostgreSQL: empresas, claves de API, series, comprobantes/cola; migraciones |
| `internal/secreto` | Cifrado AES-256-GCM de credenciales |
| `internal/pdf` | Representación impresa: PDF A4 con QR (formato SUNAT), marca de agua en Beta |
| `internal/dominio` | Modelo, validaciones, cálculo de IGV, detracción, cuotas y totales; resumen diario y baja |
| `internal/ubl` | XML UBL 2.1 (Invoice, CreditNote, DebitNote) y documentos SUNAT (SummaryDocuments, VoidedDocuments) |
| `internal/firma` | Certificados .pfx, certificado de prueba, firma XMLDSig (C14N, enveloped) |
| `internal/sunat` | Cliente SOAP (`sendBill`, `sendSummary`, `getStatus`), ZIP y lectura del CDR |
| `testdata/casos` | Comprobantes de ejemplo en JSON |

## Formato del JSON

Ver `testdata/casos/*.json`. Los montos van como texto (`"25.50"`) para no perder precisión.
- `valor_unitario` es **sin IGV** (en gratuitas, el valor referencial). `descuento` es el monto total del ítem, sin IGV.
- `afectacion_igv` (catálogo 07): `10` gravado, `11`-`16` gravado gratuito, `20` exonerado, `21` exonerado gratuito,
  `30` inafecto, `31`-`37` inafecto gratuito, `40` exportación.
- `tipo_operacion` (catálogo 51) se deduce si se omite: `1001` con detracción, `0200` con ítems de exportación, `0101` en otro caso.
- `forma_pago`: `{"tipo": "credito", "cuotas": [{"monto": "...", "fecha_pago": "YYYY-MM-DD"}]}`.
  La suma de cuotas debe ser igual al total menos la detracción.
- `detraccion`: `{"codigo": "037", "porcentaje": "12", "cuenta": "..."}`. El monto se calcula y redondea a soles enteros (solo PEN).
- Notas: `"nota": {"codigo": "07", "motivo": "...", "doc_afectado_tipo": "01", "doc_afectado": "F001-1"}`.
  Las series de notas de factura empiezan con F y las de boleta con B.
- Si se omiten `fecha_emision` y `hora_emision`, se usa la fecha y hora actual de Lima.

## Probado contra SUNAT Beta

| Caso | Resultado |
|---|---|
| Factura gravada (firma RSA-SHA256) | Aceptada (código 0) |
| Factura gravada (firma RSA-SHA1, `-sha1`) | Aceptada (código 0) |
| Factura mixta gravada + exonerada + inafecta | Aceptada (código 0) |
| Boleta gravada (envío individual) | Aceptada (código 0) |
| Factura al crédito en 2 cuotas con detracción 037 (12%) | Aceptada (código 0) |
| Factura con descuento por ítem + bonificación gravada (15) + muestra inafecta gratuita (31) | Aceptada (código 0) |
| Factura de exportación (0200) en USD | Aceptada (código 0) |
| Nota de crédito (devolución por ítem) | Aceptada (código 0) |
| Nota de débito (intereses por mora) | Aceptada (código 0) |
| Resumen diario (2 boletas + nota de boleta) y anulación de boleta (estado 3) | Recibidos con ticket; **resultado no confirmado** (ver abajo) |
| Comunicación de baja de factura | Recibida con ticket; **resultado no confirmado** (ver abajo) |

**`getStatus` en Beta:** al probar (9-nov-2026), la consulta de tickets en Beta respondía siempre errores del
propio servicio (`Server.200 Failed to establish a backside connection`, HTTP 401). `sendSummary` sí valida el XML
en forma síncrona (rechazó una primera versión con el error 2992, ya corregido) y luego entrega el ticket. `goett`
reintenta automáticamente estas fallas del servicio y, si persisten, indica el comando para consultar el ticket después.

## Pendiente (siguientes etapas)

- Confirmar el CDR de resumen y baja cuando `getStatus` de Beta funcione
- Detracción de transporte de carga (operación 1004, con origen, destino y valor referencial), detracción en USD
- Nota de crédito tipo 13 (corrección de cuotas), descuentos y cargos globales, percepciones, retenciones, ISC, ICBPER, anticipos
- Confirmar contra SUNAT Beta la respuesta final de RA/RC (`getStatus` de Beta caído al probar)
- Resumen diario como mecanismo de envío de boletas (hoy se envían una a una con `sendBill`, que SUNAT acepta)
- Administración de empresas por API o portal; rotación y revocación de claves de API
- PDF: logo de la empresa, formato ticket (80 mm) para boletas
- GRE (guía de remisión)
- Despliegue: Dockerfile, HTTPS, copias de seguridad, monitoreo
