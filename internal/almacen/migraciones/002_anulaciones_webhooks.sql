-- Webhook por empresa (el secreto firma las notificaciones; se guarda cifrado).
ALTER TABLE empresas
    ADD COLUMN webhook_url     text,
    ADD COLUMN webhook_secreto bytea;

-- Estado de anulación de cada comprobante.
ALTER TABLE comprobantes
    ADD COLUMN anulacion_estado text CHECK (anulacion_estado IN ('solicitada', 'anulado', 'rechazada')),
    ADD COLUMN anulacion_motivo text,
    ADD COLUMN anulacion_lote   uuid;

-- Correlativo diario de comunicaciones de baja (RA) y resúmenes diarios (RC).
CREATE TABLE correlativos_diarios (
    empresa_id uuid NOT NULL REFERENCES empresas (id),
    tipo       char(2) NOT NULL,
    fecha      date NOT NULL,
    ultimo     int NOT NULL DEFAULT 0,
    PRIMARY KEY (empresa_id, tipo, fecha)
);

-- Documentos asíncronos enviados con sendSummary (RA y RC). También son una cola.
CREATE TABLE lotes (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    empresa_id        uuid NOT NULL REFERENCES empresas (id),
    tipo              char(2) NOT NULL CHECK (tipo IN ('RA', 'RC')),
    fecha_generacion  date NOT NULL,
    fecha_referencia  date NOT NULL,
    correlativo       int NOT NULL,
    nombre_archivo    text NOT NULL,
    hash              text NOT NULL,
    xml               bytea NOT NULL,
    estado            text NOT NULL CHECK (estado IN ('pendiente', 'en_proceso', 'aceptado', 'rechazado', 'error')),
    ticket            text,
    intentos          int NOT NULL DEFAULT 0,
    proximo_intento   timestamptz NOT NULL DEFAULT now(),
    tomado            timestamptz, -- reserva del worker (se libera al terminar)
    ultimo_error      text,
    sunat_codigo      text,
    sunat_descripcion text,
    sunat_notas       jsonb,
    cdr_zip           bytea,
    creado            timestamptz NOT NULL DEFAULT now(),
    actualizado       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (empresa_id, tipo, fecha_generacion, correlativo)
);
CREATE INDEX lotes_cola ON lotes (proximo_intento) WHERE estado IN ('pendiente', 'en_proceso');

CREATE TABLE lote_items (
    lote_id        uuid NOT NULL REFERENCES lotes (id),
    comprobante_id uuid NOT NULL REFERENCES comprobantes (id),
    PRIMARY KEY (lote_id, comprobante_id)
);

-- Notificaciones pendientes de entregar al webhook de la empresa (outbox).
CREATE TABLE webhook_eventos (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    empresa_id      uuid NOT NULL REFERENCES empresas (id),
    evento          text NOT NULL,
    payload         jsonb NOT NULL,
    estado          text NOT NULL DEFAULT 'pendiente' CHECK (estado IN ('pendiente', 'entregado', 'fallido')),
    intentos        int NOT NULL DEFAULT 0,
    proximo_intento timestamptz NOT NULL DEFAULT now(),
    tomado          timestamptz,
    ultimo_status   int,
    ultimo_error    text,
    creado          timestamptz NOT NULL DEFAULT now(),
    entregado       timestamptz
);
CREATE INDEX webhook_eventos_cola ON webhook_eventos (proximo_intento) WHERE estado = 'pendiente';
