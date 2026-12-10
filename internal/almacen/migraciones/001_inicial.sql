-- Empresas emisoras (tenants). Los secretos se guardan cifrados con AES-256-GCM.
CREATE TABLE empresas (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    ruc              char(11) NOT NULL UNIQUE,
    razon_social     text NOT NULL,
    nombre_comercial text NOT NULL DEFAULT '',
    direccion        jsonb NOT NULL DEFAULT '{}',
    ambiente         text NOT NULL CHECK (ambiente IN ('beta', 'produccion')),
    sol_usuario      text NOT NULL,
    sol_clave        bytea NOT NULL, -- cifrado
    cert_pfx         bytea NOT NULL, -- cifrado
    cert_clave       bytea NOT NULL, -- cifrado
    activa           boolean NOT NULL DEFAULT true,
    creado           timestamptz NOT NULL DEFAULT now(),
    actualizado      timestamptz NOT NULL DEFAULT now()
);

-- Claves de API: solo se guarda el SHA-256 de la clave.
CREATE TABLE api_keys (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    empresa_id  uuid NOT NULL REFERENCES empresas (id),
    prefijo     text NOT NULL,
    hash        bytea NOT NULL UNIQUE,
    descripcion text NOT NULL DEFAULT '',
    activa      boolean NOT NULL DEFAULT true,
    creado      timestamptz NOT NULL DEFAULT now(),
    ultimo_uso  timestamptz
);

-- Correlativos por empresa, tipo y serie.
CREATE TABLE series (
    empresa_id    uuid NOT NULL REFERENCES empresas (id),
    tipo          char(2) NOT NULL,
    serie         char(4) NOT NULL,
    ultimo_numero bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (empresa_id, tipo, serie)
);

-- Comprobantes emitidos. Cada fila es también un trabajo de la cola de envío.
CREATE TABLE comprobantes (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    empresa_id        uuid NOT NULL REFERENCES empresas (id),
    tipo              char(2) NOT NULL,
    serie             char(4) NOT NULL,
    numero            bigint NOT NULL,
    fecha_emision     date NOT NULL,
    cliente_tipo_doc  text NOT NULL,
    cliente_num_doc   text NOT NULL,
    cliente_nombre    text NOT NULL,
    moneda            char(3) NOT NULL,
    total             numeric(14, 2) NOT NULL,
    datos             jsonb NOT NULL,  -- comprobante tal como se recibió
    nombre_archivo    text NOT NULL,   -- RUC-TIPO-SERIE-NUMERO
    hash              text NOT NULL,
    xml               bytea NOT NULL,  -- XML firmado (inmutable)
    estado            text NOT NULL CHECK (estado IN ('pendiente', 'enviando', 'aceptado', 'observado', 'rechazado', 'error')),
    intentos          int NOT NULL DEFAULT 0,
    proximo_intento   timestamptz NOT NULL DEFAULT now(),
    ultimo_error      text,
    sunat_codigo      text,
    sunat_descripcion text,
    sunat_notas       jsonb,
    cdr_zip           bytea,
    idempotency_key   text,
    creado            timestamptz NOT NULL DEFAULT now(),
    actualizado       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (empresa_id, tipo, serie, numero)
);

CREATE UNIQUE INDEX comprobantes_idempotencia ON comprobantes (empresa_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX comprobantes_cola ON comprobantes (proximo_intento) WHERE estado = 'pendiente';
CREATE INDEX comprobantes_empresa_creado ON comprobantes (empresa_id, creado DESC);
