# API de facturación electrónica goett — Especificación técnica

Versión 1 · 2026-11-10

## Índice

1. [Introducción](#1-introducción)
    - Abreviaturas
    - Definiciones
    - Referencias
2. [Acceso y credenciales](#2-acceso-y-credenciales)
3. [Observaciones generales](#3-observaciones-generales)
4. [Tecnología de comunicación](#4-tecnología-de-comunicación)
    - Cabeceras HTTP
    - Seguridad
    - Límites
5. [Emitir un comprobante](#5-emitir-un-comprobante)
    - Información del recurso
    - Cuerpo de la petición
    - Limitaciones del cuerpo
    - Respuesta
    - Ejemplos
6. [Consultar y listar comprobantes](#6-consultar-y-listar-comprobantes)
7. [Archivos: XML, CDR y PDF](#7-archivos-xml-cdr-y-pdf)
8. [Reintentar un comprobante](#8-reintentar-un-comprobante)
9. [Anulaciones](#9-anulaciones)
10. [Webhooks](#10-webhooks)
11. [Estados](#11-estados)
12. [Códigos de respuesta](#12-códigos-de-respuesta)
13. [Catálogos SUNAT usados](#13-catálogos-sunat-usados)
14. [Guías de remisión electrónicas (GRE)](#14-guías-de-remisión-electrónicas-gre)

---

## 1. Introducción

goett es un servicio de facturación electrónica para SUNAT. El ERP le manda los datos de
una venta en JSON y goett se encarga del resto: calcula IGV y totales, numera, genera el
XML UBL 2.1, lo firma con el certificado de la empresa, lo envía a SUNAT, guarda la
respuesta (CDR) y avisa al ERP por webhook.

Este documento describe los recursos de la API para emitir, consultar, descargar y anular
comprobantes, y las notificaciones que goett envía al ERP.

### Abreviaturas

| Abreviatura | Descripción |
|---|---|
| API | Application Programming Interface |
| REST | Representational State Transfer |
| JSON | JavaScript Object Notation |
| SUNAT | Superintendencia Nacional de Aduanas y de Administración Tributaria |
| UBL | Universal Business Language, formato XML exigido por SUNAT |
| CDR | Constancia de Recepción: la respuesta firmada de SUNAT, en ZIP |
| RA | Comunicación de baja (anulación de facturas y sus notas) |
| RC | Resumen diario (aquí, anulación de boletas y sus notas) |
| HMAC | Hash-based Message Authentication Code |
| IGV | Impuesto General a las Ventas (18 %) |

### Definiciones

| Término | Descripción |
|---|---|
| Empresa | El emisor. Cada empresa tiene su RUC, su certificado y sus claves de API |
| Comprobante | Una factura (01), boleta (03), nota de crédito (07) o nota de débito (08) |
| Documento | Serie y número del comprobante: `F001-123` |
| Lote | Una comunicación de baja (RA) o un resumen diario (RC) enviado para anular |
| Ticket | Número que SUNAT entrega al recibir un lote. Con él se consulta la respuesta |
| Webhook | URL del ERP a la que goett avisa cuando SUNAT responde |
| Obligatorio (O) | El campo siempre viene en la respuesta, o siempre hay que mandarlo |
| Opcional (Op) | El campo puede no venir en la respuesta, o puede no mandarse |

### Referencias

| Documento |
|---|
| SUNAT — Guía de elaboración de documentos XML UBL 2.1 (factura, boleta, notas) |
| SUNAT — Catálogos de la facturación electrónica (Anexo 8) |
| `README.md` del proyecto goett: instalación, comandos y casos probados en Beta |
| `testdata/casos/*.json` del proyecto goett: un JSON de ejemplo por tipo de caso |

---

## 2. Acceso y credenciales

Cada empresa recibe una o varias **claves de API**. Una clave solo ve y opera los
comprobantes de su empresa.

| Acción | Quién | Cómo |
|---|---|---|
| Registrar la empresa | Administrador de goett | `goettd empresa-crear -ruc ... -razon-social ...` |
| Crear una clave de API | Administrador de goett | `goettd apikey-crear -ruc ... -descripcion "ERP ventas"` |
| Configurar el webhook | Administrador de goett | `goettd webhook -ruc ... -url https://...` |

La clave tiene la forma `gtt_` seguida de 48 caracteres hexadecimales. Se muestra **una
sola vez** al crearla: goett guarda solo su hash.

Pendiente: alta de empresas, rotación y revocación de claves por API o portal. Hoy se
hacen con los comandos de `goettd`.

---

## 3. Observaciones generales

Lo siguiente vale para todos los recursos.

- Las peticiones y respuestas son JSON (`Content-Type: application/json`), salvo las
  descargas de archivos del capítulo 7.
- Los **montos y cantidades se mandan como texto** (`"25.50"`), no como número JSON, para
  no perder precisión. En la respuesta también van como texto (`"total": "1270.27"`).
- Los montos que se mandan son **sin IGV**. goett calcula el IGV, los totales, las
  leyendas y el monto en letras.
- Los campos que la API no conoce se **rechazan** con HTTP 422
  (`JSON inválido: json: unknown field "x"`).
- `emisor` y `numero` no se mandan: el emisor sale de la empresa de la clave y el número
  lo asigna goett. Si vienen, se ignoran.
- La emisión es **asíncrona**: `POST /v1/comprobantes` responde al instante con el
  comprobante numerado y firmado en estado `pendiente`. El envío a SUNAT ocurre después,
  con reintentos. El resultado llega por webhook o consultando el comprobante.
- Las fechas de la petición (`fecha_emision`, `fecha_pago`) son `AAAA-MM-DD` en hora de
  Lima. Las marcas de tiempo de la respuesta (`creado`, `actualizado`) van en ISO 8601
  con zona horaria (`2026-11-10T14:49:07.422857-05:00`).
- Los identificadores (`id`) son UUID.
- Errores: el cuerpo siempre es `{"error": "..."}`, con `detalles` (lista) cuando hay
  varias reglas incumplidas. Ver el capítulo 12.

---

## 4. Tecnología de comunicación

La API es REST sobre HTTP. En producción va detrás de HTTPS.

| Entorno | URL base |
|---|---|
| Local | `http://127.0.0.1:8080` |
| Producción | Por definir (HTTPS obligatorio) |

Cada empresa está registrada en un ambiente de SUNAT: `beta` (pruebas, sin valor
tributario) o `produccion`. La URL de goett es la misma; el ambiente lo decide la empresa
de la clave.

### Cabeceras HTTP

| Cabecera | Obligatoria | Valor |
|---|---|---|
| `Authorization` | sí, salvo en `/salud` | `Bearer <clave de API>` |
| `Content-Type` | sí en los `POST` | `application/json` |
| `Idempotency-Key` | no, **recomendada** al emitir | Texto de hasta 200 caracteres que identifica la venta en el ERP. Ver 5 |

### Seguridad

La autenticación es con la clave de API en la cabecera `Authorization`.

```
Authorization: Bearer gtt_3f9c...e21a
```

Sin la cabecera, HTTP 401 `falta el encabezado Authorization: Bearer <clave de API>`.
Con una clave inexistente o desactivada, HTTP 401 `clave de API inválida o inactiva`.

Las claves SOL y los certificados de las empresas se guardan cifrados (AES-256-GCM). Las
notificaciones al ERP van firmadas con HMAC-SHA256 (capítulo 10).

### Límites

| Límite | Valor |
|---|---|
| Tamaño del cuerpo al emitir | 1 MB. Con más, HTTP 413 |
| Tamaño del cuerpo al anular | 4 KB |
| Comprobantes por listado | 200 como máximo; 50 por defecto |
| Llamadas por minuto | Sin límite por ahora |

---

## 5. Emitir un comprobante

Valida los datos, calcula los totales, asigna el número, genera y firma el XML, y deja el
comprobante en cola para enviarlo a SUNAT.

### Información del recurso

| | |
|---|---|
| Descripción | Emite una factura, boleta, nota de crédito o nota de débito |
| Sub URL | `/v1/comprobantes` |
| Método HTTP | `POST` |
| Content-Type | `application/json` |
| Autenticación | `Authorization: Bearer <clave de API>` |
| Códigos de respuesta | HTTP 202 Accepted · HTTP 200 OK (repetida) · HTTP 401 · HTTP 413 · HTTP 422 |

### Cuerpo de la petición

| Nombre | Tipo | O/Op | Descripción |
|---|---|---|---|
| `tipo` | String | O | `01` factura, `03` boleta, `07` nota de crédito, `08` nota de débito |
| `serie` | String (4) | O | `F` + 3 caracteres para facturas y sus notas; `B` + 3 para boletas y sus notas. Ej. `F001`, `FC01`, `B001` |
| `moneda` | String | Op | `PEN` (por defecto) o `USD` |
| `fecha_emision` | String `AAAA-MM-DD` | Op | Por defecto, hoy en hora de Lima |
| `hora_emision` | String `HH:MM:SS` | Op | Por defecto, la hora actual de Lima |
| `tipo_operacion` | String | Op | Catálogo 51. Si falta: `1001` con detracción, `0200` con ítems de exportación, `0101` en otro caso |
| `cliente` | Cliente | O | A quién se emite |
| `items` | Lista de Item | O | Al menos uno |
| `forma_pago` | FormaPago | Op | Por defecto, contado |
| `detraccion` | Detraccion | Op | Solo facturas en PEN |
| `nota` | Nota | O en 07 y 08 | Solo notas de crédito y débito. Prohibido en 01 y 03 |

**Cliente**

| Nombre | Tipo | Ejemplo | O/Op | Descripción |
|---|---|---|---|---|
| `tipo_doc` | String | `6` | O | Catálogo 06: `6` RUC, `1` DNI, `4` carné de extranjería, `7` pasaporte, `0` sin documento |
| `num_doc` | String | `20100070970` | O | RUC de 11 dígitos o DNI de 8 |
| `razon_social` | String | `CLIENTE S.A.` | O | Nombre o razón social |

**Item**

| Nombre | Tipo | Ejemplo | O/Op | Descripción |
|---|---|---|---|---|
| `codigo` | String | `P001` | Op | Código interno del producto |
| `descripcion` | String | `PALLET DE MADERA` | O | Descripción que sale en el comprobante |
| `unidad` | String | `NIU` | Op | Catálogo 03: `NIU` unidad (por defecto), `ZZ` servicio, `KGM` kilo... |
| `cantidad` | String decimal | `"3"` | O | Mayor a cero |
| `valor_unitario` | String decimal | `"25.50"` | O | Valor **sin IGV**. En operaciones gratuitas, el valor referencial |
| `descuento` | String decimal | `"10.00"` | Op | Descuento total del ítem, sin IGV. Entre 0 y cantidad × valor unitario. No en gratuitas |
| `afectacion_igv` | String | `10` | O | Catálogo 07. Ver capítulo 13 |

**FormaPago**

| Nombre | Tipo | O/Op | Descripción |
|---|---|---|---|
| `tipo` | String | O | `contado` o `credito`. Crédito solo en facturas |
| `cuotas` | Lista de Cuota | O en crédito | Al menos una. Al contado no lleva cuotas |

**Cuota**

| Nombre | Tipo | Ejemplo | O/Op | Descripción |
|---|---|---|---|---|
| `monto` | String decimal | `"1038.50"` | O | Mayor a cero |
| `fecha_pago` | String `AAAA-MM-DD` | `2026-12-15` | O | Posterior a la fecha de emisión |

**Detraccion**

| Nombre | Tipo | Ejemplo | O/Op | Descripción |
|---|---|---|---|---|
| `codigo` | String (3) | `037` | O | Bien o servicio, catálogo 54 |
| `porcentaje` | String decimal | `"12"` | O | Mayor a 0 y hasta 100 |
| `cuenta` | String | `00-000-123456` | O | Cuenta de detracciones en el Banco de la Nación |
| `medio_pago` | String | `001` | Op | Catálogo 59. Por defecto `001` (depósito en cuenta) |

**Nota**

| Nombre | Tipo | Ejemplo | O/Op | Descripción |
|---|---|---|---|---|
| `codigo` | String | `07` | O | Motivo: catálogo 09 (crédito) o 10 (débito). Ver capítulo 13 |
| `motivo` | String | `DEVOLUCION DE 2 PALLETS` | O | Descripción del motivo |
| `doc_afectado_tipo` | String | `01` | O | `01` factura o `03` boleta |
| `doc_afectado` | String | `F001-1` | O | Serie y número del comprobante que se modifica |

### Limitaciones del cuerpo

- La factura exige cliente con RUC (`tipo_doc` 6), salvo exportación.
- Las series de facturas y sus notas empiezan con `F`; las de boletas y sus notas, con `B`.
  El documento afectado de una nota debe corresponder a su tipo.
- La afectación `40` (exportación) exige tipo de operación `02xx`.
- **Detracción**: solo en facturas y en PEN. goett calcula el monto y lo redondea a soles
  enteros.
- **Crédito**: la suma de las cuotas debe ser igual al total menos la detracción.
- Si se reenvía la misma `Idempotency-Key`, goett no emite otro comprobante: devuelve el
  ya creado con HTTP 200 y la cabecera `Idempotent-Replayed: true`. La clave es por
  empresa.
- El número se asigna por empresa, tipo y serie, sin huecos ni repetidos, aunque lleguen
  emisiones simultáneas.
- Todas las reglas incumplidas vienen juntas en `detalles` (HTTP 422).

### Respuesta

HTTP 202 con el comprobante (objeto **Comprobante**, ver 6) en estado `pendiente`, y la
cabecera `Location: /v1/comprobantes/{id}`. El `documento` (`F001-5`) y el `hash` ya son
definitivos: se pueden imprimir antes de que SUNAT responda.

### Ejemplos

**Factura gravada al contado.**

```http
POST /v1/comprobantes
Authorization: Bearer gtt_...
Content-Type: application/json
Idempotency-Key: venta-1001
```

```json
{
  "tipo": "01",
  "serie": "F001",
  "moneda": "PEN",
  "cliente": { "tipo_doc": "6", "num_doc": "20100070970", "razon_social": "CLIENTE DE PRUEBA S.A." },
  "items": [
    { "codigo": "SRV001", "descripcion": "SERVICIO DE TRANSPORTE DE CARGA LIMA - AREQUIPA",
      "unidad": "ZZ", "cantidad": "1", "valor_unitario": "1000.00", "afectacion_igv": "10" },
    { "codigo": "P001", "descripcion": "PALLET DE MADERA",
      "unidad": "NIU", "cantidad": "3", "valor_unitario": "25.50", "afectacion_igv": "10" }
  ]
}
```

Respuesta `202`. Datos reales del ambiente Beta.

```json
{
  "id": "1db17fe1-5d39-4230-8821-340d3f6a8600",
  "tipo": "01",
  "serie": "F001",
  "numero": 5,
  "documento": "F001-5",
  "fecha_emision": "2026-11-10",
  "cliente": { "num_doc": "20100070970", "razon_social": "CLIENTE DE PRUEBA S.A.", "tipo_doc": "6" },
  "moneda": "PEN",
  "total": "1270.27",
  "hash": "weM4ZGvjmSWQzW4SRbQ0F/B+CBmn1BT5tEgneVmhLgI=",
  "estado": "pendiente",
  "intentos": 0,
  "enlaces": {
    "pdf": "/v1/comprobantes/1db17fe1-5d39-4230-8821-340d3f6a8600/pdf",
    "self": "/v1/comprobantes/1db17fe1-5d39-4230-8821-340d3f6a8600",
    "xml": "/v1/comprobantes/1db17fe1-5d39-4230-8821-340d3f6a8600/xml"
  },
  "creado": "2026-11-10T14:49:07.422857-05:00",
  "actualizado": "2026-11-10T14:49:07.422857-05:00"
}
```

La misma petición otra vez, con la misma `Idempotency-Key`: HTTP `200`, cabecera
`Idempotent-Replayed: true` y el mismo cuerpo. No se emite `F001-6`.

**Factura al crédito con detracción** (servicio de transporte, 12 %). Solo se muestran
los bloques que cambian.

```json
{
  "tipo": "01",
  "serie": "F001",
  "detraccion": { "codigo": "037", "porcentaje": "12", "cuenta": "00-000-123456" },
  "forma_pago": {
    "tipo": "credito",
    "cuotas": [
      { "monto": "1038.50", "fecha_pago": "2026-12-15" },
      { "monto": "1038.50", "fecha_pago": "2027-01-15" }
    ]
  }
}
```

**Nota de crédito por devolución de ítems.**

```json
{
  "tipo": "07",
  "serie": "FC01",
  "cliente": { "tipo_doc": "6", "num_doc": "20100070970", "razon_social": "CLIENTE DE PRUEBA S.A." },
  "nota": { "codigo": "07", "motivo": "DEVOLUCION DE 2 PALLETS", "doc_afectado_tipo": "01", "doc_afectado": "F001-1" },
  "items": [
    { "codigo": "P001", "descripcion": "PALLET DE MADERA", "cantidad": "2", "valor_unitario": "25.50", "afectacion_igv": "10" }
  ]
}
```

**Datos inválidos.** Respuesta real `422`: todas las reglas incumplidas juntas.

```json
{
  "detalles": [
    "la factura requiere cliente con RUC (tipo_doc 6), salvo exportación",
    "DNI del cliente \"123\" inválido",
    "falta nombre o razón social del cliente",
    "ítem 1: la cantidad debe ser mayor a cero"
  ],
  "error": "comprobante inválido"
}
```

---

## 6. Consultar y listar comprobantes

### Información de los recursos

| Descripción | Método | Sub URL | Códigos |
|---|---|---|---|
| Leer un comprobante | `GET` | `/v1/comprobantes/{id}` | 200 · 401 · 404 |
| Listar comprobantes | `GET` | `/v1/comprobantes` | 200 · 401 |

### Parámetros del listado

Query string. Todos opcionales.

| Nombre | Tipo | Por defecto | Descripción |
|---|---|---|---|
| `estado` | String | todos | Uno de los estados del capítulo 11 |
| `tipo` | String | todos | `01`, `03`, `07` u `08` |
| `limite` | Number | `50` | De 1 a 200. Fuera de rango, 50 |

El listado viene ordenado del más reciente al más antiguo, en
`{"comprobantes": [ ... ]}`.

### Respuesta: el Comprobante

| Nombre | Tipo | Ejemplo | O/Op | Descripción |
|---|---|---|---|---|
| `id` | String UUID | `9a8d7207-...` | O | Identificador en goett. Guardarlo en el ERP |
| `tipo` | String | `01` | O | Tipo de comprobante |
| `serie` | String | `F001` | O | |
| `numero` | Number | `4` | O | Asignado por goett |
| `documento` | String | `F001-4` | O | Serie y número |
| `fecha_emision` | String | `2026-11-09` | O | |
| `cliente` | Objeto | | O | `tipo_doc`, `num_doc`, `razon_social` |
| `moneda` | String | `PEN` | O | |
| `total` | String decimal | `1270.27` | O | Importe total con IGV |
| `hash` | String | `j+RqiVl5...` | O | Valor resumen de la firma. Va en el PDF y en el QR |
| `estado` | String | `aceptado` | O | Ver capítulo 11 |
| `intentos` | Number | `1` | O | Envíos a SUNAT hechos |
| `ultimo_error` | String | | Op | Solo en `pendiente` (por qué se reintenta) y en `error` |
| `sunat` | Sunat | | Op | Respuesta de SUNAT. Falta mientras no responda |
| `anulacion` | Anulacion | | Op | Falta si nunca se pidió anular |
| `enlaces` | Objeto | | O | Rutas de `self`, `xml`, `pdf`, y `cdr` y `anulacion` cuando existen |
| `creado` | String ISO 8601 | | O | |
| `actualizado` | String ISO 8601 | | O | |

**Sunat**

| Nombre | Tipo | Ejemplo | O/Op | Descripción |
|---|---|---|---|---|
| `codigo` | String | `0` | O | `0` aceptado; `4000` o más, aceptado con observaciones; `2000`-`3999`, rechazado |
| `descripcion` | String | `La Factura numero F001-4, ha sido aceptada` | O | Mensaje de SUNAT |
| `notas` | Lista de String | | Op | Observaciones de SUNAT |

**Anulacion**

| Nombre | Tipo | Ejemplo | O/Op | Descripción |
|---|---|---|---|---|
| `id` | String UUID | | O | Id del lote. Se consulta en `/v1/anulaciones/{id}` |
| `estado` | String | `solicitada` | O | `solicitada`, `anulado` o `rechazada` |
| `motivo` | String | `ERROR EN DATOS DEL CLIENTE` | Op | |

### Ejemplo

```http
GET /v1/comprobantes/9a8d7207-80e4-43fc-b502-8f2cddace5e4
Authorization: Bearer gtt_...
```

Respuesta `200`. Datos reales de Beta: factura aceptada con una anulación en curso.

```json
{
  "id": "9a8d7207-80e4-43fc-b502-8f2cddace5e4",
  "tipo": "01",
  "serie": "F001",
  "numero": 4,
  "documento": "F001-4",
  "fecha_emision": "2026-11-09",
  "cliente": { "num_doc": "20100070970", "razon_social": "CLIENTE DE PRUEBA S.A.", "tipo_doc": "6" },
  "moneda": "PEN",
  "total": "1270.27",
  "hash": "j+RqiVl5WgwuLJGwF4T62mB3Oy90lgpHGNWfD1OvDmA=",
  "estado": "aceptado",
  "intentos": 1,
  "sunat": { "codigo": "0", "descripcion": "La Factura numero F001-4, ha sido aceptada" },
  "anulacion": {
    "id": "c4c16b0f-d2aa-4c45-ae3a-7ea15c583dca",
    "estado": "solicitada",
    "motivo": "ERROR EN DATOS DEL CLIENTE"
  },
  "enlaces": {
    "anulacion": "/v1/anulaciones/c4c16b0f-d2aa-4c45-ae3a-7ea15c583dca",
    "cdr": "/v1/comprobantes/9a8d7207-80e4-43fc-b502-8f2cddace5e4/cdr",
    "pdf": "/v1/comprobantes/9a8d7207-80e4-43fc-b502-8f2cddace5e4/pdf",
    "self": "/v1/comprobantes/9a8d7207-80e4-43fc-b502-8f2cddace5e4",
    "xml": "/v1/comprobantes/9a8d7207-80e4-43fc-b502-8f2cddace5e4/xml"
  },
  "creado": "2026-11-09T16:21:20.054455-05:00",
  "actualizado": "2026-11-09T16:21:51.908198-05:00"
}
```

---

## 7. Archivos: XML, CDR y PDF

### Información de los recursos

| Descripción | Método | Sub URL | Content-Type | Códigos |
|---|---|---|---|---|
| XML firmado enviado a SUNAT | `GET` | `/v1/comprobantes/{id}/xml` | `application/xml` | 200 · 401 · 404 |
| CDR de SUNAT (ZIP) | `GET` | `/v1/comprobantes/{id}/cdr` | `application/zip` | 200 · 401 · 404 |
| Representación impresa A4 con QR | `GET` | `/v1/comprobantes/{id}/pdf` | `application/pdf` | 200 · 401 · 404 |

La respuesta es el archivo, con `Content-Disposition` y su nombre SUNAT:

| Archivo | Nombre |
|---|---|
| XML | `20000000001-01-F001-3.xml` (adjunto) |
| CDR | `R-20000000001-01-F001-3.zip` (adjunto) |
| PDF | `20000000001-01-F001-3.pdf` (en línea, se abre en el navegador) |

### Limitaciones

- El CDR solo existe cuando SUNAT respondió. Antes, HTTP 404
  `CDR no disponible (aún no hay respuesta de SUNAT)`.
- El XML y el PDF existen desde la emisión, aunque el comprobante siga `pendiente`.
- El PDF de una empresa en ambiente `beta` lleva la marca de agua
  «SIN VALOR TRIBUTARIO».
- La empresa debe conservar el XML y el CDR. goett los guarda; el ERP puede guardar una
  copia.

---

## 8. Reintentar un comprobante

goett reintenta solo las fallas del servicio de SUNAT (red, HTTP 401 o 5xx): 10 intentos
con espera creciente de 30 s a 30 min. Cuando un comprobante queda en `error` (excepción de
SUNAT o intentos agotados), se revisa la causa en `ultimo_error` o `sunat` y se vuelve a
encolar con este recurso. Se reenvía **el mismo XML**: mismo número, mismo hash.

| | |
|---|---|
| Descripción | Vuelve a encolar un comprobante en estado `error` |
| Sub URL | `/v1/comprobantes/{id}/reintentar` |
| Método HTTP | `POST`, sin cuerpo |
| Autenticación | `Authorization: Bearer <clave de API>` |
| Códigos de respuesta | HTTP 202 Accepted · HTTP 401 · HTTP 404 · HTTP 409 Conflict |

Responde `202` con el Comprobante en estado `pendiente`. En cualquier otro estado, `409`:

```json
{ "error": "solo se pueden reintentar comprobantes en estado error" }
```

Un comprobante `rechazado` **no** se reintenta: SUNAT lo rechazó por su contenido. Se
corrige y se emite otro.

---

## 9. Anulaciones

Anula un comprobante ya aceptado por SUNAT. goett elige el mecanismo por la serie:

| Serie | Mecanismo | Identificador |
|---|---|---|
| `F...` (facturas y sus notas) | Comunicación de baja | `RA-AAAAMMDD-N` |
| `B...` (boletas y sus notas) | Resumen diario con estado 3 (anulado) | `RC-AAAAMMDD-N` |

El correlativo `N` es diario por empresa. SUNAT responde con un ticket; goett lo consulta
cada 10 s hasta tener el CDR.

### Información de los recursos

| Descripción | Método | Sub URL | Códigos |
|---|---|---|---|
| Solicitar la anulación | `POST` | `/v1/comprobantes/{id}/anular` | 202 · 400 · 401 · 404 · 409 · 422 |
| Leer una anulación | `GET` | `/v1/anulaciones/{id}` | 200 · 401 · 404 |

### Cuerpo de la petición

| Nombre | Tipo | O/Op | Descripción |
|---|---|---|---|
| `motivo` | String (1 a 100) | O | Por qué se anula. goett lo pasa a mayúsculas |

### Limitaciones

- Solo se anulan comprobantes `aceptado` u `observado`. En otro estado, `409`
  `solo se anulan comprobantes aceptados por SUNAT (estado actual: pendiente)`.
- No se puede pedir dos veces. Con una anulación `solicitada` o `anulado`, `409`
  `el comprobante ya tiene una anulación solicitada`.
- Si SUNAT **rechaza** la anulación, el comprobante queda con `anulacion.estado`
  `rechazada` y se puede volver a solicitar.
- SUNAT tiene plazos para anular. Si se vencen, rechaza la anulación.
- Sin `motivo` o con más de 100 caracteres, `422`
  `el motivo es obligatorio (máximo 100 caracteres)`. Con un cuerpo que no es JSON, `400`.

### Respuesta: la Anulación

| Nombre | Tipo | Ejemplo | O/Op | Descripción |
|---|---|---|---|---|
| `id` | String UUID | | O | Id del lote |
| `tipo` | String | `RA` | O | `RA` comunicación de baja, `RC` resumen diario |
| `identificador` | String | `RA-20261109-1` | O | Identificador enviado a SUNAT |
| `fecha_generacion` | String | `2026-11-09` | O | Día en que se generó |
| `fecha_referencia` | String | `2026-11-09` | O | Fecha de emisión de los comprobantes anulados |
| `estado` | String | `en_proceso` | O | Ver capítulo 11 |
| `ticket` | String | `1794259429706` | Op | Ticket de SUNAT. Falta mientras no se envía |
| `intentos` | Number | `1` | O | |
| `ultimo_error` | String | | Op | Última falla al enviar o consultar el ticket |
| `sunat` | Sunat | | Op | Respuesta final de SUNAT |
| `comprobantes` | Lista de String UUID | | O | Comprobantes del lote |
| `creado`, `actualizado` | String ISO 8601 | | O | |

### Ejemplos

```http
POST /v1/comprobantes/9a8d7207-80e4-43fc-b502-8f2cddace5e4/anular
Authorization: Bearer gtt_...
Content-Type: application/json
```

```json
{ "motivo": "ERROR EN DATOS DEL CLIENTE" }
```

Respuesta `202` con la Anulación en estado `pendiente` y la cabecera
`Location: /v1/anulaciones/{id}`.

Consulta posterior. Respuesta real de Beta: SUNAT recibió la baja y dio el ticket; la
consulta del ticket falló por una caída del servicio de SUNAT y goett la sigue
reintentando.

```json
{
  "id": "c4c16b0f-d2aa-4c45-ae3a-7ea15c583dca",
  "tipo": "RA",
  "identificador": "RA-20261109-1",
  "fecha_generacion": "2026-11-09",
  "fecha_referencia": "2026-11-09",
  "estado": "en_proceso",
  "ticket": "1794259429706",
  "intentos": 1,
  "ultimo_error": "SUNAT soap-env:Server.200: - Detalle: Failed to establish a backside connection",
  "comprobantes": ["9a8d7207-80e4-43fc-b502-8f2cddace5e4"],
  "creado": "2026-11-09T16:21:51.908198-05:00",
  "actualizado": "2026-11-09T16:23:05.615854-05:00"
}
```

Pedir otra vez la misma anulación: `409`.

```json
{ "error": "el comprobante ya tiene una anulación solicitada" }
```

---

## 10. Webhooks

Cuando SUNAT da una respuesta definitiva, goett hace un `POST` a la URL del ERP. Así el
ERP no tiene que consultar cada comprobante.

### Configuración

```
goettd webhook -ruc 20000000001 -url https://mi-erp.com/goett/webhook/
```

Muestra el **secreto** (`whsec_...`) una sola vez. Con `-url '""'` se desactiva.

### Eventos

| Evento | Cuándo |
|---|---|
| `comprobante.aceptado` | SUNAT aceptó el comprobante (código 0) |
| `comprobante.observado` | SUNAT lo aceptó con observaciones (código 4000 o más) |
| `comprobante.rechazado` | SUNAT lo rechazó (código 2000-3999) |
| `comprobante.error` | Excepción de SUNAT o intentos agotados. Revisar y reintentar |
| `anulacion.aceptada` | SUNAT aceptó la anulación. El comprobante queda anulado |
| `anulacion.rechazada` | SUNAT rechazó la anulación. Se puede volver a pedir |
| `anulacion.error` | No se pudo completar la anulación |

### Cabeceras

| Cabecera | Ejemplo | Descripción |
|---|---|---|
| `Content-Type` | `application/json` | |
| `User-Agent` | `goett-webhook/1` | |
| `X-Goett-Evento` | `comprobante.aceptado` | El evento |
| `X-Goett-Entrega` | UUID | Id de la notificación. Igual en todos sus reintentos: sirve para ignorar duplicados |
| `X-Goett-Timestamp` | `1794259430` | Segundos Unix del envío |
| `X-Goett-Firma` | `sha256=5f1c...` | Firma del cuerpo |

### Cuerpo

| Nombre | Tipo | O/Op | Descripción |
|---|---|---|---|
| `id` | String UUID | O | Id de la notificación (igual a `X-Goett-Entrega`) |
| `evento` | String | O | El evento |
| `creado` | String ISO 8601 | O | Cuándo ocurrió |
| `datos.comprobante` | Objeto | O | `id`, `documento`, `tipo`, `serie`, `numero`, `fecha_emision`, `moneda`, `total`, `estado`, `sunat` y `anulacion` (estos dos si existen) |
| `datos.lote` | Objeto | Op | Solo en eventos `anulacion.*`: `id`, `estado` y `sunat` del lote |

```json
{
  "id": "5b0e6a64-3f0e-4c38-9a1d-3a4c2d7f1e90",
  "evento": "comprobante.aceptado",
  "creado": "2026-11-09T16:21:51.9-05:00",
  "datos": {
    "comprobante": {
      "id": "9a8d7207-80e4-43fc-b502-8f2cddace5e4",
      "documento": "F001-4",
      "tipo": "01", "serie": "F001", "numero": 4,
      "fecha_emision": "2026-11-09",
      "moneda": "PEN", "total": "1270.27",
      "estado": "aceptado",
      "sunat": { "codigo": "0", "descripcion": "La Factura numero F001-4, ha sido aceptada" }
    }
  }
}
```

### Verificación de la firma

```
firma = "sha256=" + hex( HMAC-SHA256( secreto, X-Goett-Timestamp + "." + cuerpo ) )
```

El cuerpo es el **crudo**, tal como llegó: no se vuelve a serializar. El ERP debe:

1. Calcular la firma y compararla con `X-Goett-Firma` en tiempo constante.
2. Rechazar si el timestamp tiene más de 5 minutos (evita que se repita una notificación
   vieja).
3. Ignorar una `X-Goett-Entrega` ya procesada.
4. Responder **2xx** rápido. El trabajo pesado va a una cola.

Ejemplo en Python:

```python
import hashlib, hmac
esperada = "sha256=" + hmac.new(secreto.encode(), ts.encode() + b"." + cuerpo, hashlib.sha256).hexdigest()
valida = hmac.compare_digest(esperada, firma)
```

### Reintentos

Si el ERP no responde 2xx en 15 s, goett reintenta con espera creciente (30 s, 1 min,
2 min... hasta 30 min), **hasta 12 intentos**. Las notificaciones se guardan en la misma
transacción que el cambio de estado: no se pierden si goett se reinicia. El orden de
llegada no está garantizado; el estado vigente siempre está en `GET /v1/comprobantes/{id}`.

---

## 11. Estados

### Comprobante

| Estado | Significado | Qué hace el ERP |
|---|---|---|
| `pendiente` | En cola para enviar a SUNAT, o esperando un reintento | Esperar |
| `enviando` | Un worker lo está enviando | Esperar |
| `aceptado` | SUNAT lo aceptó | Válido |
| `observado` | Aceptado con observaciones | Válido. Revisar las `notas` |
| `rechazado` | SUNAT lo rechazó | No es válido. Corregir y emitir **otro** |
| `error` | Excepción de SUNAT o intentos agotados | Revisar y usar `/reintentar` |

```
pendiente → enviando → aceptado | observado | rechazado | error
               ↑___________________________________________|  (/reintentar)
```

### Anulación en el comprobante (`anulacion.estado`)

| Estado | Significado |
|---|---|
| `solicitada` | Lote creado, esperando la respuesta de SUNAT |
| `anulado` | SUNAT aceptó la anulación |
| `rechazada` | SUNAT la rechazó. Se puede volver a pedir |

### Lote de anulación (`/v1/anulaciones/{id}`)

| Estado | Significado |
|---|---|
| `pendiente` | Por enviar a SUNAT |
| `en_proceso` | Enviado, con ticket. goett consulta el ticket |
| `aceptado` | SUNAT aceptó |
| `rechazado` | SUNAT rechazó |
| `error` | No se pudo completar |

---

## 12. Códigos de respuesta

### Códigos de éxito

| Código | Significado | Comentario |
|---|---|---|
| 200 | OK | Lecturas. En `POST /v1/comprobantes`, una petición repetida con la misma `Idempotency-Key` (con `Idempotent-Replayed: true`) |
| 202 | Accepted | Emisión, reintento y anulación: aceptados por goett, pendientes de SUNAT |

### Códigos de error

El cuerpo de un error siempre tiene esta forma:

```json
{ "error": "<qué falló>" }
```

Cuando fallan reglas de validación, `detalles` trae una línea por regla incumplida:

```json
{ "error": "comprobante inválido", "detalles": ["ítem 1: la cantidad debe ser mayor a cero"] }
```

| Código | Significado | Causa posible | Comentario |
|---|---|---|---|
| 400 | Bad Request | Cuerpo de la anulación que no es JSON | `cuerpo inválido; se espera {"motivo": "..."}` |
| 400 | Bad Request | `Idempotency-Key` de más de 200 caracteres | |
| 401 | Unauthorized | Sin cabecera `Authorization` | `falta el encabezado Authorization: Bearer <clave de API>` |
| 401 | Unauthorized | Clave inexistente o desactivada | `clave de API inválida o inactiva` |
| 404 | Not Found | El id no existe o es de otra empresa | `comprobante no encontrado` · `anulación no encontrada` |
| 404 | Not Found | CDR pedido antes de que SUNAT responda | `CDR no disponible (aún no hay respuesta de SUNAT)` |
| 405 | Method Not Allowed | Método equivocado, p. ej. `GET` en `/reintentar` | |
| 409 | Conflict | Reintentar un comprobante que no está en `error` | `solo se pueden reintentar comprobantes en estado error` |
| 409 | Conflict | Anular uno no aceptado, o ya anulado o en anulación | `solo se anulan comprobantes aceptados por SUNAT (estado actual: X)` · `el comprobante ya tiene una anulación X` |
| 413 | Payload Too Large | Cuerpo de más de 1 MB | |
| 422 | Unprocessable Entity | JSON mal formado o con campos desconocidos | `JSON inválido: ...` en `detalles` |
| 422 | Unprocessable Entity | Reglas del comprobante incumplidas | `comprobante inválido` con `detalles` |
| 422 | Unprocessable Entity | Motivo de anulación vacío o largo | `anulación inválida` con `detalles` |
| 500 | Internal Server Error | Fallo de goett | No depende de la petición. Reintentar con la misma `Idempotency-Key` |
| 503 | Service Unavailable | `/salud` sin base de datos | |

`GET /salud` (sin autenticación) responde `200 {"ok": true}` si el servicio y la base de
datos están arriba. Sirve para el monitoreo.

---

## 13. Catálogos SUNAT usados

### Afectación del IGV (catálogo 07)

| Código | Descripción | IGV |
|---|---|---|
| `10` | Gravado — operación onerosa | 18 % |
| `11` a `16` | Gravado — retiro, bonificación, premio... (gratuito) | No se cobra; el comprobante lo informa |
| `20` | Exonerado — operación onerosa | 0 |
| `21` | Exonerado — transferencia gratuita | 0 |
| `30` | Inafecto — operación onerosa | 0 |
| `31` a `37` | Inafecto — retiro, bonificación, muestras... (gratuito) | 0 |
| `40` | Exportación | 0 |

### Motivos de nota de crédito (catálogo 09)

| Código | Descripción |
|---|---|
| `01` | Anulación de la operación |
| `02` | Anulación por error en el RUC |
| `03` | Corrección por error en la descripción |
| `04` | Descuento global |
| `05` | Descuento por ítem |
| `06` | Devolución total |
| `07` | Devolución por ítem |
| `08` | Bonificación |
| `09` | Disminución en el valor |
| `10` | Otros conceptos |
| `11` | Ajustes de operaciones de exportación |
| `12` | Ajustes afectos al IVAP |
| `13` | Corrección del monto neto pendiente de pago y/o fechas de vencimiento |

### Motivos de nota de débito (catálogo 10)

| Código | Descripción |
|---|---|
| `01` | Intereses por mora |
| `02` | Aumento en el valor |
| `03` | Penalidades / otros conceptos |
| `11` | Ajustes de operaciones de exportación |
| `12` | Ajustes afectos al IVAP |

### Tipo de operación (catálogo 51), los usados

| Código | Descripción |
|---|---|
| `0101` | Venta interna |
| `0200` | Exportación de bienes |
| `1001` | Operación sujeta a detracción |

---

## 14. Guías de remisión electrónicas (GRE)

goett emite la guía de remisión **remitente (09)** y **transportista (31)**. SUNAT las recibe por su API REST de GRE
(token OAuth2 + ticket), no por el servicio SOAP de facturas; goett lo hace en segundo plano, igual que con los
comprobantes. En Beta las guías se envían al servidor de pruebas de Nubefact (SUNAT no tiene ambiente de pruebas
para la GRE), que valida el XSD y parte de las reglas; producción es más estricta.

### Información de los recursos

| Método y ruta | Descripción |
|---|---|
| `POST /v1/guias` | Emite una guía. **202** con estado `pendiente`. Admite `Idempotency-Key` |
| `GET /v1/guias?estado=&tipo=&limite=` | Lista solo guías (`tipo`: `09` o `31`). Respuesta: `{"guias": [...]}` |
| `GET /v1/guias/{id}` | Igual que `GET /v1/comprobantes/{id}` |
| `GET /v1/guias/{id}/xml`, `/cdr`, `/pdf` | XML firmado, CDR y representación impresa |
| `POST /v1/comprobantes/{id}/reintentar` | Igual que en comprobantes (estado `error`) |
| `POST /v1/comprobantes/{id}/anular` | **409**: las guías no se anulan por comunicación de baja; se dan de baja en SUNAT Operaciones en Línea |

Las guías también aparecen en `GET /v1/comprobantes` (filtrables con `tipo=09` o `tipo=31`).

### Respuesta: la Guía

Es el mismo objeto Comprobante (sección 6), con estas diferencias:

- `moneda` y `total` **no vienen** (se omiten).
- `cliente` es el **destinatario** de la guía.
- `ticket`: ticket de SUNAT. Aparece cuando SUNAT recibió la guía; mientras la procesa, el estado sigue `pendiente`.
- `enlaces` usa `/v1/guias/{id}`.

Estados: `pendiente` (por enviar, o enviada y con `ticket` en proceso) → `enviando` → `aceptado` | `observado` |
`rechazado` | `error`. Códigos propios de goett en `sunat.codigo` con estado `error`: `GRE-CREDENCIALES` (la empresa
en producción no tiene credenciales de API GRE), `GRE-TOKEN` (SUNAT rechazó las credenciales), `GRE-RECHAZO`
(SUNAT rechazó el envío sin código), `TICKET` (SUNAT no terminó de procesar el ticket), `REINTENTOS`.

### Cuerpo de la petición

Sin `emisor` ni `numero` (los pone goett; si vienen, se ignoran). Campos desconocidos: **422**.

| Campo | Tipo | Obligatorio | Descripción |
|---|---|---|---|
| `tipo` | texto | Sí | `09` remitente, `31` transportista |
| `serie` | texto | Sí | `T` + 3 caracteres (09) o `V` + 3 caracteres (31) |
| `fecha_emision`, `hora_emision` | texto | No | Por defecto, fecha y hora actuales de Lima |
| `observaciones` | texto | No | Máximo 250 caracteres |
| `destinatario` | objeto | Sí | `tipo_doc` (catálogo 06), `num_doc`, `razon_social` |
| `remitente` | objeto | Solo 31 | Igual que `destinatario`. **Prohibido** en 09 |
| `registro_mtc` | texto | No (solo 31) | Registro MTC del emisor transportista. **Prohibido** en 09 |
| `documentos_relacionados` | lista | No | `tipo` (catálogo 61), `numero`, `emisor_ruc` (por defecto el emisor) |
| `traslado.motivo` | texto | Solo 09 | Catálogo 20. **Prohibido** en 31 |
| `traslado.descripcion_motivo` | texto | Con motivo 13 | Por defecto, el nombre del motivo; con `13` (otros) es obligatoria |
| `traslado.modalidad` | texto | Solo 09 | `01` público, `02` privado. **Prohibido** en 31 |
| `traslado.fecha_inicio` | texto | No | Por defecto la emisión; no puede ser anterior. En público es la entrega al transportista |
| `traslado.peso_bruto` | texto | Sí | Mayor a cero |
| `traslado.unidad_peso` | texto | No | `KGM` (por defecto) o `TNE` |
| `traslado.bultos` | entero | No | Solo con motivo `08` (importación) |
| `traslado.indicadores` | lista | No | `vehiculo_m1l`, `retorno_vehiculo_vacio`, `retorno_envases_vacios`, `transbordo_programado`, `traslado_total_dam_ds`, `vehiculo_conductores_tr` |
| `transportista` | objeto | Según modalidad | `ruc`, `razon_social`, `registro_mtc` (opcional) |
| `vehiculos` | lista | Según modalidad | `placa` (6 a 8 caracteres; los guiones se quitan), `tuc` (opcional). Máximo 3; el primero es el principal |
| `conductores` | lista | Según modalidad | `tipo_doc` (por defecto `1`), `num_doc`, `nombres`, `apellidos`, `licencia` (9 o 10 caracteres). Máximo 3 |
| `partida`, `llegada` | objeto | Sí | `ubigeo` (6 dígitos), `direccion`; `ruc` y `cod_local` del establecimiento (opcionales salvo motivo 04/18) |
| `items` | lista | Sí | `codigo` (opcional), `descripcion`, `unidad` (catálogo 03, por defecto `NIU`), `cantidad` |

Todos los RUC se validan con su dígito verificador.

### Reglas por motivo y modalidad

| Caso | `transportista` | `vehiculos` / `conductores` | Otras reglas |
|---|---|---|---|
| 09, modalidad `01` (público) | Obligatorio (no puede ser el emisor) | Prohibidos, salvo con el indicador `vehiculo_conductores_tr` | |
| 09, modalidad `02` (privado) | Prohibido | Al menos uno de cada uno, salvo con el indicador `vehiculo_m1l` | |
| 09, motivo `04` o `18` | | | `destinatario` debe ser el emisor; `partida` y `llegada` requieren `ruc` y `cod_local` |
| 09, motivo `13` | | | `descripcion_motivo` obligatoria |
| 09, motivo `08` | | | Único motivo que admite `bultos` |
| 31 | Prohibido | Al menos un vehículo y un conductor | `remitente` obligatorio; sin `motivo` ni `modalidad`; sin indicador `vehiculo_m1l` |

En **Beta** la guía sale con el RUC `20000000001`; donde el RUC de la empresa figure como destinatario,
establecimiento o emisor de un documento relacionado, también se reemplaza.

### Ejemplos

Remitente, transporte privado:

```json
{
  "tipo": "09",
  "serie": "T001",
  "observaciones": "ENTREGA EN HORARIO DE OFICINA",
  "destinatario": {
    "tipo_doc": "6",
    "num_doc": "20100070970",
    "razon_social": "CLIENTE DE PRUEBA S.A."
  },
  "documentos_relacionados": [
    {
      "tipo": "01",
      "numero": "F001-1"
    }
  ],
  "traslado": {
    "motivo": "01",
    "modalidad": "02",
    "peso_bruto": "120.5",
    "unidad_peso": "KGM"
  },
  "vehiculos": [
    {
      "placa": "ABC-123"
    }
  ],
  "conductores": [
    {
      "tipo_doc": "1",
      "num_doc": "44556677",
      "nombres": "JUAN CARLOS",
      "apellidos": "PEREZ ROJAS",
      "licencia": "Q44556677"
    }
  ],
  "partida": {
    "ubigeo": "150101",
    "direccion": "AV. PRUEBA 123, LIMA"
  },
  "llegada": {
    "ubigeo": "040101",
    "direccion": "CALLE MERCADERES 456, AREQUIPA"
  },
  "items": [
    {
      "codigo": "P001",
      "descripcion": "PALLET DE MADERA",
      "unidad": "NIU",
      "cantidad": "3"
    },
    {
      "codigo": "P002",
      "descripcion": "CAJA DE CARTON CORRUGADO",
      "unidad": "NIU",
      "cantidad": "50"
    }
  ]
}
```

Remitente, transporte público:

```json
{
  "tipo": "09",
  "serie": "T001",
  "destinatario": {
    "tipo_doc": "6",
    "num_doc": "20100070970",
    "razon_social": "CLIENTE DE PRUEBA S.A."
  },
  "documentos_relacionados": [
    {
      "tipo": "01",
      "numero": "F001-2"
    }
  ],
  "traslado": {
    "motivo": "01",
    "modalidad": "01",
    "peso_bruto": "1.250",
    "unidad_peso": "TNE"
  },
  "transportista": {
    "ruc": "20100128056",
    "razon_social": "TRANSPORTES DE PRUEBA S.A.C.",
    "registro_mtc": "1234567890"
  },
  "partida": {
    "ubigeo": "150101",
    "direccion": "AV. PRUEBA 123, LIMA"
  },
  "llegada": {
    "ubigeo": "130101",
    "direccion": "AV. ESPAÑA 789, TRUJILLO"
  },
  "items": [
    {
      "codigo": "SAC01",
      "descripcion": "SACO DE CEMENTO 42.5 KG",
      "unidad": "NIU",
      "cantidad": "29"
    }
  ]
}
```

### Archivos

- `GET /v1/guias/{id}/pdf` funciona desde que la guía se crea. Antes de que SUNAT responda, el PDF sale **sin código
  QR** (con una nota); el QR es la URL que SUNAT devuelve en el CDR, así que el PDF definitivo se obtiene con la guía
  `aceptado`/`observado`.
- `GET /v1/guias/{id}/cdr`: **404** hasta que haya respuesta de SUNAT.

### Webhooks

Mismos eventos, cabeceras, firma y sobre que los comprobantes (sección 10): `comprobante.aceptado`,
`comprobante.observado`, `comprobante.rechazado`, `comprobante.error`. Las guías no generan eventos `anulacion.*`.
Para distinguirlas, usar `datos.comprobante.tipo` (`"09"` o `"31"`); `moneda` y `total` no vienen.

```json
{
  "id": "6c1f...",
  "evento": "comprobante.aceptado",
  "creado": "2026-12-09T21:24:08-05:00",
  "datos": {
    "comprobante": {
      "id": "24156849-9b33-4b51-92e4-35bf133482ee",
      "documento": "T001-1",
      "tipo": "09",
      "serie": "T001",
      "numero": 1,
      "fecha_emision": "2026-12-09",
      "estado": "aceptado",
      "sunat": { "codigo": "0", "descripcion": "ACEPTADA", "notas": ["CDR de prueba"] }
    }
  }
}
```
