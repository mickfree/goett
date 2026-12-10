# Integración de goett con un ERP en Django — Instructivo

Versión 1 · 2026-11-10

## Índice

1. [Qué se va a construir](#1-qué-se-va-a-construir)
2. [Requisitos](#2-requisitos)
3. [Preparar goett](#3-preparar-goett)
4. [Configurar Django](#4-configurar-django)
5. [Modelo: campos para la facturación](#5-modelo-campos-para-la-facturación)
6. [Cliente de la API](#6-cliente-de-la-api)
7. [Armar el comprobante desde la venta](#7-armar-el-comprobante-desde-la-venta)
8. [Emitir](#8-emitir)
9. [Recibir los avisos: el webhook](#9-recibir-los-avisos-el-webhook)
10. [PDF, XML y CDR](#10-pdf-xml-y-cdr)
11. [Notas de crédito y anulaciones](#11-notas-de-crédito-y-anulaciones)
12. [Conciliación: por si se pierde un aviso](#12-conciliación-por-si-se-pierde-un-aviso)
13. [Probar la integración](#13-probar-la-integración)
14. [Paso a producción](#14-paso-a-producción)
15. [Problemas frecuentes](#15-problemas-frecuentes)
16. [Guías de remisión](#16-guías-de-remisión)

---

## 1. Qué se va a construir

El ERP no habla con SUNAT. Le manda la venta a goett y goett hace el resto.

```
 ERP Django                         goett                         SUNAT
 ──────────                         ─────                         ─────
 guarda la venta
 POST /v1/comprobantes  ─────────►  valida, numera, firma
                        ◄─────────  202 { id, documento: F001-5, estado: pendiente }
 guarda id y documento
                                    worker: envía  ─────────────►  valida
                                                   ◄─────────────  CDR (aceptado)
 POST /goett/webhook/   ◄─────────  aviso firmado: comprobante.aceptado
 actualiza estado_sunat
 GET .../pdf            ─────────►  PDF A4 con QR
```

Las piezas en Django:

| Pieza | Archivo | Para qué |
|---|---|---|
| Configuración | `settings.py` | URL de goett, clave de API y secreto del webhook |
| Campos | `models.py` | Guardar el id de goett, el documento y el estado SUNAT de cada venta |
| Cliente | `facturacion/goett.py` | Llamar a la API |
| Armado | `facturacion/comprobantes.py` | Convertir una venta en el JSON de goett |
| Webhook | `facturacion/views.py` | Recibir los avisos de goett |
| Conciliación | `management/commands/conciliar_goett.py` | Corregir estados si se perdió un aviso |

La referencia completa de la API está en *API de facturación electrónica goett —
Especificación técnica*.

---

## 2. Requisitos

| Requisito | Detalle |
|---|---|
| goett corriendo | `goettd servir`, con PostgreSQL. Ver el `README.md` de goett |
| Empresa registrada en goett | En Beta para pruebas; en producción con su certificado y su usuario SOL |
| Django 4.2 o más | Probado con el patrón estándar de vistas y comandos |
| `requests` | `pip install requests` |
| Red | Django tiene que llegar a goett, y goett tiene que llegar al webhook de Django |

---

## 3. Preparar goett

Una sola vez por empresa, en el servidor de goett:

```powershell
cd D:\erp\goett

# 1. Clave de API para el ERP. Se muestra UNA vez: copiarla.
.\bin\goettd.exe apikey-crear -ruc 20000000001 -descripcion "ERP Django"

# 2. Webhook: la URL del ERP que recibirá los avisos. Muestra el secreto UNA vez.
.\bin\goettd.exe webhook -ruc 20000000001 -url http://127.0.0.1:8000/goett/webhook/

# 3. Levantar el servicio
.\bin\goettd.exe servir -addr :8080
```

Comprobar que responde:

```powershell
curl http://127.0.0.1:8080/salud      # {"ok": true}
```

---

## 4. Configurar Django

Las credenciales van en variables de entorno o en el `.env` del ERP, **nunca** en el
código ni en git.

```ini
# .env del ERP
GOETT_URL=http://127.0.0.1:8080
GOETT_API_KEY=gtt_3f9c...
GOETT_WEBHOOK_SECRETO=whsec_...
```

```python
# settings.py
import os

GOETT_URL = os.environ.get("GOETT_URL", "http://127.0.0.1:8080")
GOETT_API_KEY = os.environ["GOETT_API_KEY"]
GOETT_WEBHOOK_SECRETO = os.environ["GOETT_WEBHOOK_SECRETO"]

INSTALLED_APPS += ["facturacion"]
```

Crear la app si no existe: `python manage.py startapp facturacion`.

---

## 5. Modelo: campos para la facturación

Se agregan a la venta (o al modelo que represente el comprobante en el ERP).

```python
# ventas/models.py
from django.db import models

class Venta(models.Model):
    # ... campos existentes del ERP ...

    ESTADOS_SUNAT = [
        ("sin_enviar", "Sin enviar"),
        ("invalido", "Datos inválidos"),
        ("pendiente", "Pendiente"),
        ("enviando", "Enviando"),
        ("aceptado", "Aceptado"),
        ("observado", "Aceptado con observaciones"),
        ("rechazado", "Rechazado"),
        ("error", "Error"),
        ("anulando", "Anulación en curso"),
        ("anulado", "Anulado"),
    ]
    goett_id = models.CharField(max_length=36, blank=True, db_index=True)
    documento = models.CharField(max_length=13, blank=True)   # F001-123
    hash_cpe = models.CharField(max_length=64, blank=True)
    estado_sunat = models.CharField(max_length=12, choices=ESTADOS_SUNAT, default="sin_enviar")
    sunat_mensaje = models.TextField(blank=True)
```

```powershell
python manage.py makemigrations ventas
python manage.py migrate
```

**Guardar el `goett_id` es lo más importante**: con él se consulta el estado, se baja el
PDF y se anula.

---

## 6. Cliente de la API

Un solo módulo concentra las llamadas. Si cambia la API, se cambia aquí.

```python
# facturacion/goett.py
import requests
from django.conf import settings


class ErrorGoett(Exception):
    """goett respondió con un error HTTP. `datos` trae {"error": ..., "detalles": [...]}."""

    def __init__(self, status, datos):
        super().__init__(f"goett {status}: {datos}")
        self.status = status
        self.datos = datos

    @property
    def detalles(self):
        if isinstance(self.datos, dict):
            return self.datos.get("detalles") or [self.datos.get("error", "")]
        return [str(self.datos)]


def _peticion(metodo, ruta, **kwargs):
    cabeceras = {"Authorization": f"Bearer {settings.GOETT_API_KEY}"}
    cabeceras.update(kwargs.pop("headers", {}))
    r = requests.request(metodo, settings.GOETT_URL + ruta,
                         headers=cabeceras, timeout=15, **kwargs)
    if r.status_code >= 400:
        try:
            datos = r.json()
        except ValueError:
            datos = r.text
        raise ErrorGoett(r.status_code, datos)
    return r


def emitir(datos, clave_idempotencia):
    r = _peticion("POST", "/v1/comprobantes", json=datos,
                  headers={"Idempotency-Key": clave_idempotencia})
    return r.json()


def consultar(goett_id):
    return _peticion("GET", f"/v1/comprobantes/{goett_id}").json()


def listar(estado="", tipo="", limite=200):
    params = {"estado": estado, "tipo": tipo, "limite": limite}
    return _peticion("GET", "/v1/comprobantes", params=params).json()["comprobantes"]


def archivo(goett_id, cual):
    """cual: 'pdf', 'xml' o 'cdr'. Devuelve los bytes."""
    return _peticion("GET", f"/v1/comprobantes/{goett_id}/{cual}").content


def reintentar(goett_id):
    return _peticion("POST", f"/v1/comprobantes/{goett_id}/reintentar").json()


def anular(goett_id, motivo):
    return _peticion("POST", f"/v1/comprobantes/{goett_id}/anular",
                     json={"motivo": motivo}).json()
```

---

## 7. Armar el comprobante desde la venta

Reglas que hay que respetar al armar el JSON:

- **Montos como texto** y **sin IGV**: `str(Decimal("25.50"))`. Nunca `float`.
- No se mandan `emisor` ni `numero`: goett los pone.
- Factura (`01`, serie `F...`) solo a clientes con RUC. Con DNI, boleta (`03`, serie
  `B...`).
- Campos que goett no conoce dan error 422: no agregar campos propios del ERP.

```python
# facturacion/comprobantes.py
from decimal import Decimal

SERIE_FACTURA = "F001"
SERIE_BOLETA = "B001"


def _texto(valor):
    return str(Decimal(valor).normalize()) if valor is not None else None


def datos_comprobante(venta):
    es_factura = venta.cliente.tipo_documento == "6"   # RUC
    datos = {
        "tipo": "01" if es_factura else "03",
        "serie": SERIE_FACTURA if es_factura else SERIE_BOLETA,
        "moneda": venta.moneda,                         # "PEN" o "USD"
        "fecha_emision": venta.fecha.isoformat(),       # AAAA-MM-DD
        "cliente": {
            "tipo_doc": venta.cliente.tipo_documento,   # 6 RUC, 1 DNI, 0 sin documento
            "num_doc": venta.cliente.numero_documento,
            "razon_social": venta.cliente.nombre,
        },
        "items": [
            {
                "codigo": d.producto.codigo,
                "descripcion": d.descripcion or d.producto.nombre,
                "unidad": d.producto.unidad_sunat,      # NIU bienes, ZZ servicios
                "cantidad": _texto(d.cantidad),
                "valor_unitario": _texto(d.precio_sin_igv),
                "afectacion_igv": d.producto.afectacion_igv or "10",
                **({"descuento": _texto(d.descuento)} if d.descuento else {}),
            }
            for d in venta.detalles.select_related("producto")
        ],
    }

    if venta.es_credito:
        datos["forma_pago"] = {
            "tipo": "credito",
            "cuotas": [{"monto": _texto(c.monto), "fecha_pago": c.fecha.isoformat()}
                       for c in venta.cuotas.all()],
        }

    if venta.detraccion_codigo:                         # p. ej. 037 transporte
        datos["detraccion"] = {
            "codigo": venta.detraccion_codigo,
            "porcentaje": _texto(venta.detraccion_porcentaje),
            "cuenta": venta.empresa.cuenta_detracciones,
        }
    return datos
```

Los nombres de campos del ERP (`tipo_documento`, `precio_sin_igv`, `unidad_sunat`...)
son de ejemplo: se cambian por los reales.

**Si el ERP guarda precios con IGV**, el valor unitario sin IGV es
`(precio_con_igv / Decimal("1.18")).quantize(Decimal("0.0000000001"))`. Conviene usar
muchos decimales para que el total cuadre con el del ERP.

**Crédito con detracción**: la suma de las cuotas debe ser el total menos la detracción
(redondeada a soles enteros). Si no cuadra, goett responde 422 con el monto esperado.

---

## 8. Emitir

La emisión se hace **después** de que la venta quedó guardada (`on_commit`). Si la
transacción del ERP se revierte, no se emite nada.

```python
# facturacion/servicios.py
import logging

import requests
from django.db import transaction
from . import goett
from .comprobantes import datos_comprobante

log = logging.getLogger(__name__)


def facturar(venta):
    """Emite el comprobante de la venta. Se puede llamar varias veces sin duplicar."""
    try:
        r = goett.emitir(datos_comprobante(venta), clave_idempotencia=f"venta-{venta.pk}")
    except goett.ErrorGoett as e:
        if e.status == 422:
            venta.estado_sunat = "invalido"
            venta.sunat_mensaje = "\n".join(e.detalles)
            venta.save(update_fields=["estado_sunat", "sunat_mensaje"])
            return
        raise                                   # 401, 500...: que lo vea quien llamó
    except requests.RequestException:
        log.exception("goett no responde; venta %s queda sin_enviar", venta.pk)
        return                                  # la conciliación la volverá a intentar

    venta.goett_id = r["id"]
    venta.documento = r["documento"]
    venta.hash_cpe = r["hash"]
    venta.estado_sunat = r["estado"]
    venta.save(update_fields=["goett_id", "documento", "hash_cpe", "estado_sunat"])


def registrar_venta(form):
    with transaction.atomic():
        venta = form.save()
        transaction.on_commit(lambda: facturar(venta))
    return venta
```

### La clave de idempotencia

`Idempotency-Key: venta-{pk}` identifica la venta. Si la misma venta se manda dos veces
(doble clic, timeout de red, reintento), goett devuelve **el mismo** comprobante con
HTTP 200 en vez de emitir otro. Por eso `facturar` se puede llamar sin miedo.

Una venta corregida tras un **rechazo** necesita una clave nueva (por ejemplo
`venta-{pk}-2`), porque es otro comprobante.

### Con Celery (opcional)

Si el ERP ya usa Celery, conviene mandar la emisión a una tarea para no frenar la
pantalla de venta:

```python
@shared_task(autoretry_for=(requests.RequestException,), retry_backoff=True, max_retries=10)
def tarea_facturar(venta_id):
    facturar(Venta.objects.get(pk=venta_id))

transaction.on_commit(lambda: tarea_facturar.delay(venta.pk))
```

---

## 9. Recibir los avisos: el webhook

goett avisa cuando SUNAT responde. La vista verifica la firma, ignora duplicados y
actualiza la venta.

```python
# facturacion/views.py
import hashlib
import hmac
import json
import time

from django.conf import settings
from django.core.cache import cache
from django.http import HttpResponse
from django.views.decorators.csrf import csrf_exempt
from django.views.decorators.http import require_POST

from ventas.models import Venta

ESTADO_POR_EVENTO = {
    "anulacion.aceptada": "anulado",
    "anulacion.rechazada": None,   # se conserva el estado anterior (aceptado)
    "anulacion.error": None,
}


def _firma_valida(request):
    ts = request.headers.get("X-Goett-Timestamp", "")
    firma = request.headers.get("X-Goett-Firma", "")
    if not ts.isdigit() or abs(time.time() - int(ts)) > 300:
        return False
    esperada = "sha256=" + hmac.new(
        settings.GOETT_WEBHOOK_SECRETO.encode(),
        ts.encode() + b"." + request.body,          # el cuerpo crudo, sin re-serializar
        hashlib.sha256,
    ).hexdigest()
    return hmac.compare_digest(esperada, firma)


@csrf_exempt
@require_POST
def webhook_goett(request):
    if not _firma_valida(request):
        return HttpResponse(status=401)

    entrega = request.headers.get("X-Goett-Entrega", "")
    if not cache.add(f"goett-entrega-{entrega}", 1, timeout=7 * 86400):
        return HttpResponse(status=200)             # ya procesado

    evento = json.loads(request.body)
    comp = evento["datos"]["comprobante"]
    sunat = comp.get("sunat") or {}
    if evento["evento"].startswith("anulacion."):
        sunat = (evento["datos"].get("lote") or {}).get("sunat") or sunat

    venta = Venta.objects.filter(goett_id=comp["id"]).first()
    if venta is None:
        return HttpResponse(status=200)             # no es nuestro: no reintentar

    if evento["evento"].startswith("comprobante."):
        venta.estado_sunat = comp["estado"]
    elif ESTADO_POR_EVENTO.get(evento["evento"]):
        venta.estado_sunat = ESTADO_POR_EVENTO[evento["evento"]]
    elif venta.estado_sunat == "anulando":
        venta.estado_sunat = comp["estado"]         # anulación fallida: vuelve a aceptado
    venta.sunat_mensaje = sunat.get("descripcion", "")
    venta.save(update_fields=["estado_sunat", "sunat_mensaje"])

    # Trabajo pesado (correo al cliente, contabilidad...) a una cola, no aquí.
    return HttpResponse(status=200)
```

```python
# urls.py del proyecto
from django.urls import path
from facturacion.views import webhook_goett

urlpatterns += [path("goett/webhook/", webhook_goett)]
```

### Reglas del webhook

| Regla | Por qué |
|---|---|
| Verificar la firma con el **cuerpo crudo** (`request.body`) | Si se re-serializa el JSON, la firma no cuadra |
| Rechazar timestamps de más de 5 minutos | Evita que alguien repita un aviso viejo |
| Ignorar `X-Goett-Entrega` repetidas | goett reintenta: el mismo aviso puede llegar dos veces |
| Responder 2xx en menos de 15 s | Si no, goett lo da por fallido y reintenta (hasta 12 veces) |
| `csrf_exempt` | goett no tiene token CSRF; la firma reemplaza esa protección |
| `cache` compartida (Redis, base de datos) | Con varios procesos de Django, la caché local no ve los duplicados de los demás |

---

## 10. PDF, XML y CDR

goett genera el PDF A4 con el QR que exige SUNAT. El ERP lo pide cuando lo necesita.

```python
# facturacion/views.py
from django.contrib.auth.decorators import login_required
from django.http import Http404, HttpResponse
from django.shortcuts import get_object_or_404
from . import goett

TIPOS = {"pdf": "application/pdf", "xml": "application/xml", "cdr": "application/zip"}


@login_required
def archivo_venta(request, pk, cual):
    if cual not in TIPOS:
        raise Http404
    venta = get_object_or_404(Venta, pk=pk, goett_id__gt="")
    try:
        contenido = goett.archivo(venta.goett_id, cual)
    except goett.ErrorGoett as e:
        if e.status == 404:
            raise Http404("Aún no disponible")      # p. ej. CDR antes de que SUNAT responda
        raise
    nombre = f"{venta.documento}.{'zip' if cual == 'cdr' else cual}"
    disposicion = "inline" if cual == "pdf" else "attachment"
    return HttpResponse(contenido, content_type=TIPOS[cual],
                        headers={"Content-Disposition": f'{disposicion}; filename="{nombre}"'})
```

```python
path("ventas/<int:pk>/<str:cual>/", archivo_venta, name="venta-archivo"),
```

En la plantilla: `<a href="{% url 'venta-archivo' venta.pk 'pdf' %}">Ver PDF</a>`.

Para **enviar el PDF por correo** al aceptarse, se baja con `goett.archivo(id, "pdf")`
desde una tarea disparada por el webhook, y se adjunta.

---

## 11. Notas de crédito y anulaciones

### Nota de crédito

Es otra emisión, con `tipo` `07`, serie `FC01` (de factura) o `BC01` (de boleta) y el
bloque `nota`:

```python
def datos_nota_credito(devolucion):
    venta = devolucion.venta
    datos = datos_comprobante(venta)                # mismo cliente
    datos.update({
        "tipo": "07",
        "serie": "FC01" if venta.documento.startswith("F") else "BC01",
        "nota": {
            "codigo": "07",                         # devolución por ítem (catálogo 09)
            "motivo": devolucion.motivo.upper(),
            "doc_afectado_tipo": "01" if venta.documento.startswith("F") else "03",
            "doc_afectado": venta.documento,        # F001-123
        },
        "items": [...],                             # solo lo devuelto
    })
    datos.pop("forma_pago", None)
    datos.pop("detraccion", None)
    return datos

goett.emitir(datos_nota_credito(dev), clave_idempotencia=f"nc-{dev.pk}")
```

### Anulación

Solo para comprobantes **aceptados**. goett elige solo comunicación de baja (facturas) o
resumen diario (boletas).

```python
def anular_venta(venta, motivo):
    try:
        goett.anular(venta.goett_id, motivo[:100])
    except goett.ErrorGoett as e:
        if e.status == 409:                         # no aceptado aún, o ya anulado
            raise ValueError(e.datos["error"])
        raise
    venta.estado_sunat = "anulando"
    venta.save(update_fields=["estado_sunat"])
    # El resultado llega por webhook: anulacion.aceptada → "anulado"
```

**Anular o emitir nota de crédito.** SUNAT tiene plazos para anular por comunicación de
baja o resumen. Fuera de plazo, o si el cliente ya usó la factura, lo correcto es una
nota de crédito `01` (anulación de la operación).

---

## 12. Conciliación: por si se pierde un aviso

Los webhooks se reintentan 12 veces, pero si el ERP estuvo caído más tiempo, un aviso se
puede perder. Un comando periódico corrige los estados consultando a goett.

```python
# facturacion/management/commands/conciliar_goett.py
from datetime import timedelta
from django.core.management.base import BaseCommand
from django.utils import timezone
from facturacion import goett
from facturacion.servicios import facturar
from ventas.models import Venta


class Command(BaseCommand):
    help = "Sincroniza con goett las ventas sin respuesta final de SUNAT"

    def handle(self, *args, **opts):
        # 1. Ventas que nunca llegaron a goett (goett estaba caído al emitir).
        for venta in Venta.objects.filter(estado_sunat="sin_enviar", goett_id=""):
            facturar(venta)

        # 2. Ventas esperando respuesta hace más de 10 minutos.
        limite = timezone.now() - timedelta(minutes=10)
        abiertas = Venta.objects.filter(
            estado_sunat__in=["pendiente", "enviando", "anulando"],
            actualizado__lt=limite,
        ).exclude(goett_id="")
        for venta in abiertas:
            c = goett.consultar(venta.goett_id)
            nuevo = c["estado"]
            anulacion = (c.get("anulacion") or {}).get("estado")
            if anulacion == "anulado":
                nuevo = "anulado"
            elif anulacion == "solicitada":
                nuevo = "anulando"
            if nuevo != venta.estado_sunat:
                venta.estado_sunat = nuevo
                venta.sunat_mensaje = (c.get("sunat") or {}).get("descripcion", "")
                venta.save(update_fields=["estado_sunat", "sunat_mensaje"])
                self.stdout.write(f"{venta.documento}: {nuevo}")
```

Se programa cada 15 minutos con el Programador de tareas de Windows, cron o Celery beat:

```powershell
python manage.py conciliar_goett
```

(Asume que `Venta` tiene un campo `actualizado = models.DateTimeField(auto_now=True)`.)

---

## 13. Probar la integración

### En Beta

Con la empresa en ambiente `beta`, todo es real salvo el valor tributario: SUNAT valida
y responde, el PDF sale con la marca «SIN VALOR TRIBUTARIO».

| Prueba | Qué se espera |
|---|---|
| Venta a cliente con RUC | `F001-n`, aviso `comprobante.aceptado`, PDF con QR |
| Venta a cliente con DNI | `B001-n`, aceptada |
| Doble clic al guardar | Un solo comprobante (misma `Idempotency-Key`) |
| Cantidad 0 en un ítem | Venta en `invalido` con el mensaje de goett |
| Apagar goett y vender | Venta en `sin_enviar`; la conciliación la emite al volver goett |
| Apagar Django y emitir | goett reintenta el aviso; llega al volver Django |
| Anular una factura aceptada | `anulando`, y `anulado` al llegar `anulacion.aceptada` |

Para que goett (en otra máquina) llegue al webhook de un Django local, sirve un túnel
(`ngrok http 8000`) y se configura esa URL con `goettd webhook`.

### Pruebas automáticas en Django

El cliente se reemplaza por un doble, sin llamar a goett:

```python
from unittest import mock
from django.test import TestCase

class FacturarTest(TestCase):
    @mock.patch("facturacion.servicios.goett.emitir")
    def test_guarda_documento(self, emitir):
        emitir.return_value = {"id": "9a8d7207-80e4-43fc-b502-8f2cddace5e4",
                               "documento": "F001-4", "hash": "abc", "estado": "pendiente"}
        venta = crear_venta_de_prueba()
        facturar(venta)
        venta.refresh_from_db()
        self.assertEqual(venta.documento, "F001-4")
        self.assertEqual(emitir.call_args.kwargs["clave_idempotencia"], f"venta-{venta.pk}")
```

Y el webhook, firmando como goett:

```python
import hashlib, hmac, json, time
from django.test import override_settings

@override_settings(GOETT_WEBHOOK_SECRETO="whsec_prueba")
def test_webhook_aceptado(self):
    cuerpo = json.dumps({"id": "e1", "evento": "comprobante.aceptado", "creado": "",
                         "datos": {"comprobante": {"id": self.venta.goett_id, "estado": "aceptado",
                                                   "sunat": {"codigo": "0", "descripcion": "ok"}}}}).encode()
    ts = str(int(time.time()))
    firma = "sha256=" + hmac.new(b"whsec_prueba", ts.encode() + b"." + cuerpo, hashlib.sha256).hexdigest()
    r = self.client.post("/goett/webhook/", cuerpo, content_type="application/json",
                         HTTP_X_GOETT_TIMESTAMP=ts, HTTP_X_GOETT_FIRMA=firma, HTTP_X_GOETT_ENTREGA="e1")
    self.assertEqual(r.status_code, 200)
```

---

## 14. Paso a producción

| Paso | Detalle |
|---|---|
| Empresa en producción | `goettd empresa-crear -ambiente produccion -sol-usuario ... -cert certificado.pfx ...` |
| Clave de API nueva | La de Beta no sirve: es de otra empresa |
| HTTPS | goett detrás de un proxy con certificado (Caddy, Nginx). `GOETT_URL=https://...` |
| Webhook público | URL HTTPS del ERP. Volver a correr `goettd webhook` y actualizar el secreto |
| Series | Confirmar con contabilidad las series a usar (`F001`, `B001`, `FC01`...) |
| Conciliación programada | El comando del capítulo 12, cada 15 minutos |
| Monitoreo | Alerta si `GET /salud` falla, o si hay ventas en `error` o `rechazado` |

**En producción cada comprobante es real**: tiene efectos tributarios y no se borra. Los
errores se corrigen con notas de crédito o anulaciones.

---

## 15. Problemas frecuentes

| Síntoma | Causa | Solución |
|---|---|---|
| `401 clave de API inválida o inactiva` | Clave mal copiada, o de otra empresa o ambiente | Crear otra con `goettd apikey-crear` |
| `422 JSON inválido: unknown field "x"` | Se mandó un campo que goett no conoce | Quitarlo; ver la especificación |
| `422 la factura requiere cliente con RUC` | Factura a un cliente con DNI | Emitir boleta (`03`, serie `B...`) |
| `422 la suma de cuotas ... debe ser igual al monto pendiente` | Cuotas que no restan la detracción | Usar el monto que indica el mensaje |
| Totales distintos a los del ERP por céntimos | El ERP redondea el precio sin IGV a 2 decimales | Mandar `valor_unitario` con más decimales |
| El webhook responde 401 | Secreto equivocado, o se verificó un JSON re-serializado | Usar `request.body` y el secreto de `goettd webhook` |
| El webhook responde 403 | Falta `csrf_exempt` | Agregarlo a la vista |
| Ventas que se quedan en `pendiente` | goett con el worker apagado, o SUNAT caído | `goettd servir` en modo `todo`; revisar `ultimo_error` |
| Venta en `error` | Excepción de SUNAT (credenciales, certificado) o intentos agotados | Ver `sunat_mensaje`, corregir y `goett.reintentar(id)` |
| Venta `rechazada` | SUNAT rechazó el contenido | Corregir y emitir otro con una clave de idempotencia nueva |

---

## 16. Guías de remisión

La especificación completa (campos, reglas por motivo y modalidad, ejemplos) está en la sección 14 de
`api-goett-especificacion-2026-11-10.md`. Aquí, lo que cambia en el ERP.

### Cliente

```python
# facturacion/goett.py
def emitir_guia(datos, clave_idempotencia):
    r = _peticion("POST", "/v1/guias", json=datos,
                  headers={"Idempotency-Key": clave_idempotencia})
    return r.json()


def consultar_guia(goett_id):
    return _peticion("GET", f"/v1/guias/{goett_id}").json()


def listar_guias(estado="", tipo="", limite=200):
    params = {"estado": estado, "tipo": tipo, "limite": limite}
    return _peticion("GET", "/v1/guias", params=params).json()["guias"]


def archivo_guia(goett_id, cual):
    """cual: 'pdf', 'xml' o 'cdr'."""
    return _peticion("GET", f"/v1/guias/{goett_id}/{cual}").content
```

`reintentar(goett_id)` sirve igual para guías. `anular` no: responde **409** (la baja de una guía se hace en SUNAT
Operaciones en Línea).

### Armar la guía

Igual que con la venta: el ERP arma el JSON **sin** `emisor` ni `numero`. Usar como clave de idempotencia el id del
despacho (p. ej. `f"despacho-{despacho.pk}"`). Errores de datos llegan como **422** con la lista en `detalles`.

- Transporte propio: `"modalidad": "02"`, con `vehiculos` y `conductores` (o el indicador `vehiculo_m1l` para
  vehículos M1/L), sin `transportista`.
- Transporte contratado: `"modalidad": "01"`, con `transportista` (`registro_mtc` opcional), sin vehículos ni
  conductores.
- Placa sin guion; si viene con guion, goett lo quita.

### Webhook: separar guías de comprobantes

Las guías usan los mismos eventos `comprobante.*`. El webhook de la sección 9 busca `Venta` por `goett_id` y, si no
la encuentra, responde 200 ("no es nuestro"); por eso hay que enrutar por `tipo` **antes**:

```python
# facturacion/views.py (dentro de webhook_goett, después de leer `comp`)
    if comp["tipo"] in ("09", "31"):
        despacho = Despacho.objects.filter(goett_id=comp["id"]).first()
        if despacho is not None:
            despacho.estado_sunat = comp["estado"]
            despacho.sunat_mensaje = (comp.get("sunat") or {}).get("descripcion", "")
            despacho.save(update_fields=["estado_sunat", "sunat_mensaje"])
        return HttpResponse(status=200)
```

### Tiempos y PDF

- La guía queda `pendiente` mientras SUNAT procesa el ticket (normalmente segundos). El campo `ticket` aparece cuando
  SUNAT la recibió.
- El PDF se puede pedir desde el inicio, pero **sin QR** hasta que SUNAT responda: entregar al conductor el PDF
  descargado después de `comprobante.aceptado`.
- En producción, la empresa necesita credenciales de API GRE (`goettd empresa-gre`). Sin ellas, la guía queda en
  `error` con `sunat.codigo = "GRE-CREDENCIALES"`; tras configurarlas, `reintentar`.
