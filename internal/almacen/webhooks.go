package almacen

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---------- datos de los eventos ----------

type EventoSunat struct {
	Codigo      string   `json:"codigo"`
	Descripcion string   `json:"descripcion"`
	Notas       []string `json:"notas,omitempty"`
}

type EventoAnulacion struct {
	Estado string  `json:"estado"`
	Motivo string  `json:"motivo,omitempty"`
	LoteID *string `json:"lote_id,omitempty"`
}

// EventoComprobante es la forma en que un comprobante viaja en las notificaciones.
type EventoComprobante struct {
	ID           string           `json:"id"`
	Documento    string           `json:"documento"`
	Tipo         string           `json:"tipo"`
	Serie        string           `json:"serie"`
	Numero       int64            `json:"numero"`
	FechaEmision string           `json:"fecha_emision"`
	Moneda       string           `json:"moneda,omitempty"` // vacío en guías
	Total        string           `json:"total,omitempty"`  // vacío en guías
	Estado       string           `json:"estado"`
	Sunat        *EventoSunat     `json:"sunat,omitempty"`
	Anulacion    *EventoAnulacion `json:"anulacion,omitempty"`
}

func EventoDe(r *Registro) EventoComprobante {
	e := EventoComprobante{
		ID: r.ID, Documento: r.Documento(), Tipo: r.Tipo, Serie: r.Serie, Numero: r.Numero,
		FechaEmision: r.FechaEmision, Moneda: r.Moneda, Total: r.Total, Estado: r.Estado,
	}
	if r.SunatCodigo != nil {
		e.Sunat = &EventoSunat{Codigo: *r.SunatCodigo, Notas: r.SunatNotas}
		if r.SunatDescripcion != nil {
			e.Sunat.Descripcion = *r.SunatDescripcion
		}
	}
	if r.AnulacionEstado != nil {
		e.Anulacion = &EventoAnulacion{Estado: *r.AnulacionEstado, LoteID: r.AnulacionLote}
		if r.AnulacionMotivo != nil {
			e.Anulacion.Motivo = *r.AnulacionMotivo
		}
	}
	return e
}

// encolarEvento registra una notificación dentro de la transacción tx, solo si
// la empresa tiene un webhook configurado (patrón outbox: si la transacción se
// revierte, la notificación tampoco existe).
func encolarEvento(ctx context.Context, tx pgx.Tx, empresaID, evento string, datos any) error {
	payload, err := json.Marshal(datos)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO webhook_eventos (empresa_id, evento, payload)
		SELECT id, $2, $3 FROM empresas WHERE id = $1 AND webhook_url IS NOT NULL`, empresaID, evento, payload)
	return err
}

// ---------- configuración ----------

// ConfigurarWebhook define la URL de notificaciones de la empresa y genera un
// secreto nuevo para firmarlas. Con url vacía, desactiva el webhook.
func (a *Almacen) ConfigurarWebhook(ctx context.Context, empresaID, destino string) (string, error) {
	if err := a.requiereCifrador(); err != nil {
		return "", err
	}
	if destino == "" {
		_, err := a.pool.Exec(ctx, `UPDATE empresas SET webhook_url = NULL, webhook_secreto = NULL, actualizado = now() WHERE id = $1`, empresaID)
		return "", err
	}
	u, err := url.Parse(destino)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("URL de webhook inválida: %q (debe ser http:// o https://)", destino)
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secreto := "whsec_" + hex.EncodeToString(b)
	_, err = a.pool.Exec(ctx, `UPDATE empresas SET webhook_url = $2, webhook_secreto = $3, actualizado = now() WHERE id = $1`,
		empresaID, destino, a.cif.Cifrar([]byte(secreto)))
	return secreto, err
}

// ---------- cola de entrega ----------

type Evento struct {
	ID       string
	Evento   string
	Payload  []byte
	Intentos int // incluye el intento actual
	URL      string
	Secreto  string
	Creado   time.Time
}

// TomarEvento reserva la siguiente notificación pendiente. Devuelve nil si no hay.
func (a *Almacen) TomarEvento(ctx context.Context) (*Evento, error) {
	if err := a.requiereCifrador(); err != nil {
		return nil, err
	}
	var e Evento
	var url *string
	var secreto []byte
	err := a.pool.QueryRow(ctx, `
		WITH t AS (
			UPDATE webhook_eventos SET tomado = now(), intentos = intentos + 1
			WHERE id = (
				SELECT id FROM webhook_eventos
				WHERE estado = 'pendiente' AND proximo_intento <= now()
				  AND (tomado IS NULL OR tomado < now() - interval '5 minutes')
				ORDER BY proximo_intento
				FOR UPDATE SKIP LOCKED
				LIMIT 1)
			RETURNING id, empresa_id, evento, payload, intentos, creado)
		SELECT t.id::text, t.evento, t.payload, t.intentos, t.creado, e.webhook_url, e.webhook_secreto
		FROM t JOIN empresas e ON e.id = t.empresa_id`,
	).Scan(&e.ID, &e.Evento, &e.Payload, &e.Intentos, &e.Creado, &url, &secreto)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if url == nil || secreto == nil {
		// El webhook se desactivó después de encolar: se descarta.
		return &e, a.FinalizarEvento(ctx, e.ID, "fallido", 0, "webhook desactivado")
	}
	e.URL = *url
	s, err := a.cif.Descifrar(secreto)
	if err != nil {
		return nil, err
	}
	e.Secreto = string(s)
	return &e, nil
}

// FinalizarEvento marca la notificación como entregada o fallida.
func (a *Almacen) FinalizarEvento(ctx context.Context, id, estado string, status int, motivo string) error {
	_, err := a.pool.Exec(ctx, `
		UPDATE webhook_eventos SET estado = $2, ultimo_status = NULLIF($3, 0), ultimo_error = NULLIF($4, ''),
			tomado = NULL, entregado = CASE WHEN $2 = 'entregado' THEN now() END
		WHERE id = $1`, id, estado, status, motivo)
	return err
}

// ReprogramarEvento devuelve la notificación a la cola para otro intento.
func (a *Almacen) ReprogramarEvento(ctx context.Context, id string, status int, motivo string, cuando time.Time) error {
	_, err := a.pool.Exec(ctx, `
		UPDATE webhook_eventos SET tomado = NULL, proximo_intento = $2, ultimo_status = NULLIF($3, 0), ultimo_error = $4
		WHERE id = $1`, id, cuando, status, motivo)
	return err
}
