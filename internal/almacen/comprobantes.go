package almacen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"goett/internal/dominio"
)

// Estados de un comprobante.
const (
	EstadoPendiente = "pendiente" // en cola para enviar a SUNAT
	EstadoEnviando  = "enviando"  // un worker lo está enviando
	EstadoAceptado  = "aceptado"
	EstadoObservado = "observado" // aceptado con observaciones
	EstadoRechazado = "rechazado"
	EstadoError     = "error" // no se pudo enviar; requiere revisión
)

// Firmado es el resultado de generar y firmar el XML de un comprobante numerado.
type Firmado struct {
	NombreArchivo string
	Hash          string
	XML           []byte
}

type NuevoComprobante struct {
	EmpresaID      string
	IdempotencyKey string
	Comprobante    *dominio.Comprobante // validado y calculado; el número se asigna aquí
	// Firmar genera y firma el XML una vez asignado el número.
	Firmar func(c *dominio.Comprobante) (*Firmado, error)
}

// Registro es la vista de un comprobante guardado.
type Registro struct {
	ID               string
	EmpresaID        string
	Tipo             string
	Serie            string
	Numero           int64
	FechaEmision     string
	ClienteTipoDoc   string
	ClienteNumDoc    string
	ClienteNombre    string
	Moneda           string
	Total            string
	NombreArchivo    string
	Hash             string
	Estado           string
	Intentos         int
	ProximoIntento   time.Time
	UltimoError      *string
	SunatCodigo      *string
	SunatDescripcion *string
	SunatNotas       []string
	TieneCDR         bool
	AnulacionEstado  *string // solicitada, anulado o rechazada
	AnulacionMotivo  *string
	AnulacionLote    *string
	Creado           time.Time
	Actualizado      time.Time
}

func (r *Registro) Documento() string { return fmt.Sprintf("%s-%d", r.Serie, r.Numero) }

const colsRegistro = `id::text, empresa_id::text, tipo, serie, numero, fecha_emision::text,
	cliente_tipo_doc, cliente_num_doc, cliente_nombre, moneda, total::text, nombre_archivo, hash,
	estado, intentos, proximo_intento, ultimo_error, sunat_codigo, sunat_descripcion, sunat_notas,
	cdr_zip IS NOT NULL, anulacion_estado, anulacion_motivo, anulacion_lote::text, creado, actualizado`

func scanRegistro(row pgx.Row) (*Registro, error) {
	var r Registro
	var notas []byte
	err := row.Scan(&r.ID, &r.EmpresaID, &r.Tipo, &r.Serie, &r.Numero, &r.FechaEmision,
		&r.ClienteTipoDoc, &r.ClienteNumDoc, &r.ClienteNombre, &r.Moneda, &r.Total, &r.NombreArchivo, &r.Hash,
		&r.Estado, &r.Intentos, &r.ProximoIntento, &r.UltimoError, &r.SunatCodigo, &r.SunatDescripcion, &notas,
		&r.TieneCDR, &r.AnulacionEstado, &r.AnulacionMotivo, &r.AnulacionLote, &r.Creado, &r.Actualizado)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoEncontrado
	}
	if err != nil {
		return nil, err
	}
	if len(notas) > 0 {
		if err := json.Unmarshal(notas, &r.SunatNotas); err != nil {
			return nil, err
		}
	}
	return &r, nil
}

// CrearComprobante asigna el siguiente correlativo de la serie, firma el XML y
// lo guarda en estado pendiente, todo en una transacción: si algo falla, el
// número no se consume y no quedan huecos en la numeración.
//
// Si llega una IdempotencyKey ya usada por la empresa, devuelve el comprobante
// existente y existente = true, sin crear otro.
func (a *Almacen) CrearComprobante(ctx context.Context, n NuevoComprobante) (reg *Registro, existente bool, err error) {
	if n.IdempotencyKey != "" {
		if r, err := a.porIdempotencia(ctx, n.EmpresaID, n.IdempotencyKey); err == nil {
			return r, true, nil
		} else if !errors.Is(err, ErrNoEncontrado) {
			return nil, false, err
		}
	}

	c := n.Comprobante
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)

	// Bloquea la fila de la serie hasta el commit: dos emisiones simultáneas
	// de la misma serie se ordenan aquí y nunca reciben el mismo número.
	var numero int64
	err = tx.QueryRow(ctx, `
		INSERT INTO series (empresa_id, tipo, serie, ultimo_numero) VALUES ($1, $2, $3, 1)
		ON CONFLICT (empresa_id, tipo, serie) DO UPDATE SET ultimo_numero = series.ultimo_numero + 1
		RETURNING ultimo_numero`, n.EmpresaID, c.Tipo, c.Serie).Scan(&numero)
	if err != nil {
		return nil, false, err
	}
	if numero > 99999999 {
		return nil, false, fmt.Errorf("la serie %s llegó al número máximo; use una serie nueva", c.Serie)
	}
	c.Numero = numero

	f, err := n.Firmar(c)
	if err != nil {
		return nil, false, err
	}
	// Se guarda el comprobante normalizado (con número, emisor, fecha y hora
	// definitivos) para poder regenerar la representación impresa idéntica.
	datos, err := json.Marshal(c)
	if err != nil {
		return nil, false, err
	}

	var idem *string
	if n.IdempotencyKey != "" {
		idem = &n.IdempotencyKey
	}
	reg, err = scanRegistro(tx.QueryRow(ctx, `
		INSERT INTO comprobantes (empresa_id, tipo, serie, numero, fecha_emision, cliente_tipo_doc,
			cliente_num_doc, cliente_nombre, moneda, total, datos, nombre_archivo, hash, xml, estado, idempotency_key)
		VALUES ($1, $2, $3, $4, $5::text::date, $6, $7, $8, $9, $10::text::numeric, $11, $12, $13, $14, 'pendiente', $15)
		RETURNING `+colsRegistro,
		n.EmpresaID, c.Tipo, c.Serie, numero, c.FechaEmision, c.Cliente.TipoDoc,
		c.Cliente.NumDoc, c.Cliente.RazonSocial, c.Moneda, c.Totales.Total.StringFixed(2), datos,
		f.NombreArchivo, f.Hash, f.XML, idem))
	if err != nil {
		var pgErr *pgconn.PgError
		if idem != nil && errors.As(err, &pgErr) && pgErr.ConstraintName == "comprobantes_idempotencia" {
			// Otra petición con la misma clave ganó la carrera; el rollback libera el número.
			tx.Rollback(ctx)
			r, err := a.porIdempotencia(ctx, n.EmpresaID, n.IdempotencyKey)
			return r, err == nil, err
		}
		return nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, err
	}
	return reg, false, nil
}

func (a *Almacen) porIdempotencia(ctx context.Context, empresaID, clave string) (*Registro, error) {
	return scanRegistro(a.pool.QueryRow(ctx,
		`SELECT `+colsRegistro+` FROM comprobantes WHERE empresa_id = $1 AND idempotency_key = $2`, empresaID, clave))
}

// ObtenerComprobante busca un comprobante de la empresa (nunca de otra).
func (a *Almacen) ObtenerComprobante(ctx context.Context, empresaID, id string) (*Registro, error) {
	return scanRegistro(a.pool.QueryRow(ctx,
		`SELECT `+colsRegistro+` FROM comprobantes WHERE empresa_id = $1 AND id = $2`, empresaID, id))
}

type Filtro struct {
	Estado string
	Tipo   string
	Limite int
}

func (a *Almacen) ListarComprobantes(ctx context.Context, empresaID string, f Filtro) ([]*Registro, error) {
	if f.Limite <= 0 || f.Limite > 200 {
		f.Limite = 50
	}
	rows, err := a.pool.Query(ctx, `
		SELECT `+colsRegistro+` FROM comprobantes
		WHERE empresa_id = $1 AND ($2 = '' OR estado = $2) AND ($3 = '' OR tipo = $3)
		ORDER BY creado DESC LIMIT $4`, empresaID, f.Estado, f.Tipo, f.Limite)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Registro
	for rows.Next() {
		r, err := scanRegistro(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Archivo devuelve el XML firmado ("xml") o el ZIP del CDR ("cdr").
func (a *Almacen) Archivo(ctx context.Context, empresaID, id, cual string) ([]byte, string, error) {
	col := map[string]string{"xml": "xml", "cdr": "cdr_zip"}[cual]
	if col == "" {
		return nil, "", fmt.Errorf("archivo %q desconocido", cual)
	}
	var data []byte
	var nombre string
	err := a.pool.QueryRow(ctx, `SELECT `+col+`, nombre_archivo FROM comprobantes WHERE empresa_id = $1 AND id = $2`,
		empresaID, id).Scan(&data, &nombre)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && data == nil) {
		return nil, "", ErrNoEncontrado
	}
	return data, nombre, err
}

// Datos devuelve el comprobante normalizado (JSON) y su hash.
func (a *Almacen) Datos(ctx context.Context, empresaID, id string) ([]byte, string, error) {
	var datos []byte
	var hash string
	err := a.pool.QueryRow(ctx, `SELECT datos, hash FROM comprobantes WHERE empresa_id = $1 AND id = $2`,
		empresaID, id).Scan(&datos, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNoEncontrado
	}
	return datos, hash, err
}

// Reintentar vuelve a poner en cola un comprobante en estado error.
func (a *Almacen) Reintentar(ctx context.Context, empresaID, id string) (*Registro, error) {
	r, err := scanRegistro(a.pool.QueryRow(ctx, `
		UPDATE comprobantes SET estado = 'pendiente', proximo_intento = now(), intentos = 0, actualizado = now()
		WHERE empresa_id = $1 AND id = $2 AND estado = 'error'
		RETURNING `+colsRegistro, empresaID, id))
	if errors.Is(err, ErrNoEncontrado) {
		if _, err2 := a.ObtenerComprobante(ctx, empresaID, id); err2 == nil {
			return nil, errors.New("solo se pueden reintentar comprobantes en estado error")
		}
	}
	return r, err
}

// ---------- cola de envío ----------

// Trabajo es un comprobante tomado de la cola para enviarlo a SUNAT.
type Trabajo struct {
	ID            string
	EmpresaID     string
	Documento     string
	NombreArchivo string
	XML           []byte
	Intentos      int // incluye el intento actual
}

// TomarTrabajo reserva el siguiente comprobante pendiente. FOR UPDATE SKIP LOCKED
// permite varios workers en paralelo sin que dos tomen el mismo. Devuelve nil si no hay.
func (a *Almacen) TomarTrabajo(ctx context.Context) (*Trabajo, error) {
	var t Trabajo
	var serie string
	var numero int64
	err := a.pool.QueryRow(ctx, `
		UPDATE comprobantes SET estado = 'enviando', intentos = intentos + 1, actualizado = now()
		WHERE id = (
			SELECT id FROM comprobantes
			WHERE estado = 'pendiente' AND proximo_intento <= now()
			ORDER BY proximo_intento
			FOR UPDATE SKIP LOCKED
			LIMIT 1)
		RETURNING id::text, empresa_id::text, serie, numero, nombre_archivo, xml, intentos`,
	).Scan(&t.ID, &t.EmpresaID, &serie, &numero, &t.NombreArchivo, &t.XML, &t.Intentos)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.Documento = fmt.Sprintf("%s-%d", serie, numero)
	return &t, nil
}

// Resultado es la respuesta definitiva de SUNAT para un comprobante.
type Resultado struct {
	Estado      string // aceptado, observado, rechazado o error
	Codigo      string
	Descripcion string
	Notas       []string
	CDR         []byte
}

// RegistrarResultado guarda la respuesta definitiva y, en la misma transacción,
// encola la notificación al webhook de la empresa (evento comprobante.<estado>).
func (a *Almacen) RegistrarResultado(ctx context.Context, id string, r Resultado) error {
	var notas []byte
	if len(r.Notas) > 0 {
		notas, _ = json.Marshal(r.Notas)
	}
	var ultimoError *string
	if r.Estado == EstadoError {
		msg := r.Codigo + ": " + r.Descripcion
		ultimoError = &msg
	}
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	reg, err := scanRegistro(tx.QueryRow(ctx, `
		UPDATE comprobantes SET estado = $2, sunat_codigo = $3, sunat_descripcion = $4, sunat_notas = $5,
			cdr_zip = $6, ultimo_error = $7, actualizado = now()
		WHERE id = $1
		RETURNING `+colsRegistro, id, r.Estado, r.Codigo, r.Descripcion, notas, r.CDR, ultimoError))
	if err != nil {
		return err
	}
	if err := encolarEvento(ctx, tx, reg.EmpresaID, "comprobante."+reg.Estado, map[string]any{
		"comprobante": EventoDe(reg),
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Reprogramar devuelve el comprobante a la cola para reintentar en el momento indicado.
func (a *Almacen) Reprogramar(ctx context.Context, id, motivo string, cuando time.Time) error {
	_, err := a.pool.Exec(ctx, `
		UPDATE comprobantes SET estado = 'pendiente', proximo_intento = $2, ultimo_error = $3, actualizado = now()
		WHERE id = $1`, id, cuando, motivo)
	return err
}

// RecuperarColgados devuelve a la cola los comprobantes que quedaron "enviando"
// por más tiempo del indicado (p. ej. si el proceso se cayó a mitad de un envío).
func (a *Almacen) RecuperarColgados(ctx context.Context, antiguedad time.Duration) (int64, error) {
	tag, err := a.pool.Exec(ctx, `
		UPDATE comprobantes SET estado = 'pendiente', proximo_intento = now(), actualizado = now(),
			ultimo_error = 'recuperado: el envío anterior no terminó'
		WHERE estado = 'enviando' AND actualizado < now() - make_interval(secs => $1)`, antiguedad.Seconds())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
