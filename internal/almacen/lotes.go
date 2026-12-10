package almacen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Estados de un lote (comunicación de baja RA o resumen diario RC).
const (
	LotePendiente = "pendiente"  // por enviar con sendSummary
	LoteEnProceso = "en_proceso" // enviado; consultando el ticket
	LoteAceptado  = "aceptado"
	LoteRechazado = "rechazado"
	LoteError     = "error"
)

// ErrConflicto indica que la operación no es posible por el estado actual.
type ErrConflicto struct{ Msg string }

func (e *ErrConflicto) Error() string { return e.Msg }

type NuevoLote struct {
	EmpresaID       string
	ComprobanteID   string
	Motivo          string
	Tipo            string // RA o RC
	FechaGeneracion string
	FechaReferencia string
	// Firmar genera y firma el XML una vez asignado el correlativo del día.
	Firmar func(correlativo int) (*Firmado, error)
}

type Lote struct {
	ID               string
	EmpresaID        string
	Tipo             string
	FechaGeneracion  string
	FechaReferencia  string
	Correlativo      int
	Estado           string
	Ticket           *string
	Intentos         int
	UltimoError      *string
	SunatCodigo      *string
	SunatDescripcion *string
	SunatNotas       []string
	TieneCDR         bool
	Comprobantes     []string
	Creado           time.Time
	Actualizado      time.Time
}

// Identificador devuelve RA-YYYYMMDD-N o RC-YYYYMMDD-N.
func (l *Lote) Identificador() string {
	return fmt.Sprintf("%s-%s-%d", l.Tipo, strings.ReplaceAll(l.FechaGeneracion, "-", ""), l.Correlativo)
}

const colsLote = `l.id::text, l.empresa_id::text, l.tipo, l.fecha_generacion::text, l.fecha_referencia::text,
	l.correlativo, l.estado, l.ticket, l.intentos, l.ultimo_error, l.sunat_codigo, l.sunat_descripcion,
	l.sunat_notas, l.cdr_zip IS NOT NULL, l.creado, l.actualizado,
	ARRAY(SELECT comprobante_id::text FROM lote_items WHERE lote_id = l.id)`

func scanLote(row pgx.Row) (*Lote, error) {
	var l Lote
	var notas []byte
	err := row.Scan(&l.ID, &l.EmpresaID, &l.Tipo, &l.FechaGeneracion, &l.FechaReferencia, &l.Correlativo,
		&l.Estado, &l.Ticket, &l.Intentos, &l.UltimoError, &l.SunatCodigo, &l.SunatDescripcion, &notas,
		&l.TieneCDR, &l.Creado, &l.Actualizado, &l.Comprobantes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoEncontrado
	}
	if err != nil {
		return nil, err
	}
	if len(notas) > 0 {
		if err := json.Unmarshal(notas, &l.SunatNotas); err != nil {
			return nil, err
		}
	}
	return &l, nil
}

// CrearLote registra la solicitud de anulación de un comprobante: bloquea el
// comprobante, asigna el correlativo del día, firma el XML y lo deja en cola.
func (a *Almacen) CrearLote(ctx context.Context, n NuevoLote) (*Lote, error) {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var estado string
	var anulacion *string
	err = tx.QueryRow(ctx, `SELECT estado, anulacion_estado FROM comprobantes WHERE id = $1 AND empresa_id = $2 FOR UPDATE`,
		n.ComprobanteID, n.EmpresaID).Scan(&estado, &anulacion)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoEncontrado
	}
	if err != nil {
		return nil, err
	}
	if estado != EstadoAceptado && estado != EstadoObservado {
		return nil, &ErrConflicto{fmt.Sprintf("solo se anulan comprobantes aceptados por SUNAT (estado actual: %s)", estado)}
	}
	if anulacion != nil && *anulacion != "rechazada" {
		return nil, &ErrConflicto{fmt.Sprintf("el comprobante ya tiene una anulación %s", *anulacion)}
	}

	var correlativo int
	err = tx.QueryRow(ctx, `
		INSERT INTO correlativos_diarios (empresa_id, tipo, fecha, ultimo) VALUES ($1, $2, $3::text::date, 1)
		ON CONFLICT (empresa_id, tipo, fecha) DO UPDATE SET ultimo = correlativos_diarios.ultimo + 1
		RETURNING ultimo`, n.EmpresaID, n.Tipo, n.FechaGeneracion).Scan(&correlativo)
	if err != nil {
		return nil, err
	}
	f, err := n.Firmar(correlativo)
	if err != nil {
		return nil, err
	}

	var loteID string
	err = tx.QueryRow(ctx, `
		INSERT INTO lotes (empresa_id, tipo, fecha_generacion, fecha_referencia, correlativo, nombre_archivo, hash, xml, estado)
		VALUES ($1, $2, $3::text::date, $4::text::date, $5, $6, $7, $8, 'pendiente')
		RETURNING id::text`,
		n.EmpresaID, n.Tipo, n.FechaGeneracion, n.FechaReferencia, correlativo, f.NombreArchivo, f.Hash, f.XML).Scan(&loteID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO lote_items (lote_id, comprobante_id) VALUES ($1, $2)`, loteID, n.ComprobanteID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE comprobantes SET anulacion_estado = 'solicitada', anulacion_motivo = $2, anulacion_lote = $3, actualizado = now()
		WHERE id = $1`, n.ComprobanteID, n.Motivo, loteID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return a.ObtenerLote(ctx, n.EmpresaID, loteID)
}

func (a *Almacen) ObtenerLote(ctx context.Context, empresaID, id string) (*Lote, error) {
	return scanLote(a.pool.QueryRow(ctx, `SELECT `+colsLote+` FROM lotes l WHERE l.empresa_id = $1 AND l.id = $2`, empresaID, id))
}

// ---------- cola de lotes ----------

type TrabajoLote struct {
	ID            string
	EmpresaID     string
	Identificador string
	NombreArchivo string
	XML           []byte
	Ticket        string // vacío: falta enviar; con valor: falta consultar
	Intentos      int
}

// TomarLote reserva el siguiente lote por enviar o por consultar. Devuelve nil si no hay.
func (a *Almacen) TomarLote(ctx context.Context) (*TrabajoLote, error) {
	var t TrabajoLote
	var ticket *string
	var tipo, fecha string
	var corr int
	err := a.pool.QueryRow(ctx, `
		UPDATE lotes SET tomado = now(), intentos = intentos + 1, actualizado = now()
		WHERE id = (
			SELECT id FROM lotes
			WHERE estado IN ('pendiente', 'en_proceso') AND proximo_intento <= now()
			  AND (tomado IS NULL OR tomado < now() - interval '5 minutes')
			ORDER BY proximo_intento
			FOR UPDATE SKIP LOCKED
			LIMIT 1)
		RETURNING id::text, empresa_id::text, tipo, fecha_generacion::text, correlativo, nombre_archivo, xml, ticket, intentos`,
	).Scan(&t.ID, &t.EmpresaID, &tipo, &fecha, &corr, &t.NombreArchivo, &t.XML, &ticket, &t.Intentos)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if ticket != nil {
		t.Ticket = *ticket
	}
	t.Identificador = fmt.Sprintf("%s-%s-%d", tipo, strings.ReplaceAll(fecha, "-", ""), corr)
	return &t, nil
}

// GuardarTicket registra el ticket de sendSummary; el lote pasa a consultarse desde "cuando".
func (a *Almacen) GuardarTicket(ctx context.Context, id, ticket string, cuando time.Time) error {
	_, err := a.pool.Exec(ctx, `
		UPDATE lotes SET estado = 'en_proceso', ticket = $2, intentos = 0, proximo_intento = $3,
			tomado = NULL, ultimo_error = NULL, actualizado = now()
		WHERE id = $1`, id, ticket, cuando)
	return err
}

func (a *Almacen) ReprogramarLote(ctx context.Context, id, motivo string, cuando time.Time) error {
	_, err := a.pool.Exec(ctx, `
		UPDATE lotes SET tomado = NULL, proximo_intento = $2, ultimo_error = NULLIF($3, ''), actualizado = now()
		WHERE id = $1`, id, cuando, motivo)
	return err
}

// FinalizarLote guarda la respuesta definitiva del lote, actualiza la anulación
// de sus comprobantes y encola los eventos anulacion.<estado>.
func (a *Almacen) FinalizarLote(ctx context.Context, id string, r Resultado) error {
	var notas []byte
	if len(r.Notas) > 0 {
		notas, _ = json.Marshal(r.Notas)
	}
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var empresaID string
	err = tx.QueryRow(ctx, `
		UPDATE lotes SET estado = $2, sunat_codigo = $3, sunat_descripcion = $4, sunat_notas = $5, cdr_zip = $6,
			tomado = NULL, ultimo_error = CASE WHEN $2 = 'error' THEN $3 || ': ' || $4 END, actualizado = now()
		WHERE id = $1
		RETURNING empresa_id::text`, id, r.Estado, r.Codigo, r.Descripcion, notas, r.CDR).Scan(&empresaID)
	if err != nil {
		return err
	}
	anulacion := "rechazada"
	if r.Estado == LoteAceptado {
		anulacion = "anulado"
	}
	rows, err := tx.Query(ctx, `
		UPDATE comprobantes SET anulacion_estado = $2, actualizado = now()
		FROM lote_items li
		WHERE li.lote_id = $1 AND comprobantes.id = li.comprobante_id
		RETURNING `+colsRegistro, id, anulacion)
	if err != nil {
		return err
	}
	var regs []*Registro
	for rows.Next() {
		reg, err := scanRegistro(rows)
		if err != nil {
			rows.Close()
			return err
		}
		regs = append(regs, reg)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	evento := map[string]string{LoteAceptado: "anulacion.aceptada", LoteRechazado: "anulacion.rechazada"}[r.Estado]
	if evento == "" {
		evento = "anulacion.error"
	}
	for _, reg := range regs {
		if err := encolarEvento(ctx, tx, empresaID, evento, map[string]any{
			"comprobante": EventoDe(reg),
			"lote": map[string]any{"id": id, "estado": r.Estado,
				"sunat": EventoSunat{Codigo: r.Codigo, Descripcion: r.Descripcion, Notas: r.Notas}},
		}); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
