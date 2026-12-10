-- Guías de remisión electrónicas (09 remitente, 31 transportista).

-- Credenciales de la API REST de GRE (SUNAT Operaciones en Línea > Credenciales de API SUNAT).
-- Solo producción; en Beta se usa el servidor de pruebas de Nubefact.
ALTER TABLE empresas
    ADD COLUMN gre_client_id     text,
    ADD COLUMN gre_client_secret bytea; -- cifrado

-- Las guías van en la misma tabla y cola que los comprobantes. No tienen moneda
-- ni total; el cliente es el destinatario. El envío es asíncrono: el ticket se
-- guarda y el worker lo consulta hasta obtener el CDR.
ALTER TABLE comprobantes
    ALTER COLUMN moneda DROP NOT NULL,
    ALTER COLUMN total DROP NOT NULL,
    ADD COLUMN ticket text;
