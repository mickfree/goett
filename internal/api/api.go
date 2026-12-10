// Package api expone el servicio por HTTP (JSON).
//
//	POST /v1/comprobantes                   emitir (202, asíncrono)
//	GET  /v1/comprobantes                   listar (?estado=&tipo=&limite=)
//	GET  /v1/comprobantes/{id}              consultar estado
//	GET  /v1/comprobantes/{id}/xml          XML firmado
//	GET  /v1/comprobantes/{id}/cdr          CDR (ZIP)
//	GET  /v1/comprobantes/{id}/pdf          representación impresa (PDF con QR)
//	POST /v1/comprobantes/{id}/reintentar   volver a encolar uno en estado error
//	POST /v1/comprobantes/{id}/anular       anular (comunicación de baja o resumen diario)
//	POST /v1/guias                          emitir guía de remisión 09/31 (202, asíncrono)
//	GET  /v1/guias[/{id}[/xml|/cdr|/pdf]]   igual que /v1/comprobantes, solo guías
//	GET  /v1/anulaciones/{id}               estado de una anulación
//	GET  /salud                             sin autenticación
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"goett/internal/almacen"
	"goett/internal/dominio"
	"goett/internal/servicio"
)

type API struct {
	Servicio *servicio.Servicio
	Almacen  *almacen.Almacen
	Log      *slog.Logger
}

func (a *API) Handler() http.Handler {
	if a.Log == nil {
		a.Log = slog.Default()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /salud", a.salud)
	mux.Handle("POST /v1/comprobantes", a.auth(a.emitir(a.Servicio.Emitir, "comprobante inválido")))
	mux.Handle("POST /v1/guias", a.auth(a.emitir(a.Servicio.EmitirGuia, "guía inválida")))
	mux.Handle("GET /v1/guias", a.auth(a.listarGuias))
	mux.Handle("GET /v1/guias/{id}", a.auth(a.obtener))
	mux.Handle("GET /v1/guias/{id}/xml", a.auth(a.archivo("xml")))
	mux.Handle("GET /v1/guias/{id}/cdr", a.auth(a.archivo("cdr")))
	mux.Handle("GET /v1/guias/{id}/pdf", a.auth(a.pdf))
	mux.Handle("GET /v1/comprobantes", a.auth(a.listar))
	mux.Handle("GET /v1/comprobantes/{id}", a.auth(a.obtener))
	mux.Handle("GET /v1/comprobantes/{id}/xml", a.auth(a.archivo("xml")))
	mux.Handle("GET /v1/comprobantes/{id}/cdr", a.auth(a.archivo("cdr")))
	mux.Handle("GET /v1/comprobantes/{id}/pdf", a.auth(a.pdf))
	mux.Handle("POST /v1/comprobantes/{id}/reintentar", a.auth(a.reintentar))
	mux.Handle("POST /v1/comprobantes/{id}/anular", a.auth(a.anular))
	mux.Handle("GET /v1/anulaciones/{id}", a.auth(a.obtenerAnulacion))
	return a.registrarPeticiones(mux)
}

// ---------- middleware ----------

type claveCtx struct{}

func empresaDe(r *http.Request) string { return r.Context().Value(claveCtx{}).(string) }

func (a *API) auth(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clave, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || clave == "" {
			responderError(w, http.StatusUnauthorized, "falta el encabezado Authorization: Bearer <clave de API>", nil)
			return
		}
		empresaID, err := a.Almacen.Autenticar(r.Context(), strings.TrimSpace(clave))
		if errors.Is(err, almacen.ErrNoAutorizado) {
			responderError(w, http.StatusUnauthorized, "clave de API inválida o inactiva", nil)
			return
		}
		if err != nil {
			a.errorInterno(w, r, err)
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), claveCtx{}, empresaID)))
	})
}

type grabador struct {
	http.ResponseWriter
	status int
}

func (g *grabador) WriteHeader(s int) { g.status = s; g.ResponseWriter.WriteHeader(s) }

func (a *API) registrarPeticiones(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inicio := time.Now()
		g := &grabador{ResponseWriter: w, status: http.StatusOK}
		h.ServeHTTP(g, r)
		a.Log.Info("http", "metodo", r.Method, "ruta", r.URL.Path, "status", g.status, "ms", time.Since(inicio).Milliseconds())
	})
}

// ---------- handlers ----------

func (a *API) salud(w http.ResponseWriter, r *http.Request) {
	if err := a.Almacen.Ping(r.Context()); err != nil {
		responderError(w, http.StatusServiceUnavailable, "base de datos no disponible", nil)
		return
	}
	responderJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type emisor func(ctx context.Context, empresaID string, datos []byte, idem string) (*almacen.Registro, bool, error)

func (a *API) emitir(emitir emisor, msgInvalido string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		datos, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			responderError(w, http.StatusRequestEntityTooLarge, "cuerpo demasiado grande (máximo 1 MB)", nil)
			return
		}
		idem := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if len(idem) > 200 {
			responderError(w, http.StatusBadRequest, "Idempotency-Key demasiado larga (máximo 200)", nil)
			return
		}

		reg, existente, err := emitir(r.Context(), empresaDe(r), datos, idem)
		var ev *servicio.ErrValidacion
		switch {
		case errors.As(err, &ev):
			responderError(w, http.StatusUnprocessableEntity, msgInvalido, detalles(ev.Err))
			return
		case err != nil:
			a.errorInterno(w, r, err)
			return
		}
		status := http.StatusAccepted
		if existente {
			status = http.StatusOK
			w.Header().Set("Idempotent-Replayed", "true")
		}
		v := vista(reg)
		w.Header().Set("Location", v.Enlaces["self"])
		responderJSON(w, status, v)
	}
}

var reUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func idValido(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !reUUID.MatchString(id) {
		responderError(w, http.StatusNotFound, "comprobante no encontrado", nil)
		return "", false
	}
	return id, true
}

func (a *API) obtener(w http.ResponseWriter, r *http.Request) {
	id, ok := idValido(w, r)
	if !ok {
		return
	}
	reg, err := a.Almacen.ObtenerComprobante(r.Context(), empresaDe(r), id)
	if errors.Is(err, almacen.ErrNoEncontrado) {
		responderError(w, http.StatusNotFound, "comprobante no encontrado", nil)
		return
	}
	if err != nil {
		a.errorInterno(w, r, err)
		return
	}
	responderJSON(w, http.StatusOK, vista(reg))
}

func (a *API) listar(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limite, _ := strconv.Atoi(q.Get("limite"))
	regs, err := a.Almacen.ListarComprobantes(r.Context(), empresaDe(r), almacen.Filtro{
		Estado: q.Get("estado"), Tipo: q.Get("tipo"), Limite: limite,
	})
	if err != nil {
		a.errorInterno(w, r, err)
		return
	}
	out := make([]vistaComprobante, 0, len(regs))
	for _, reg := range regs {
		out = append(out, vista(reg))
	}
	responderJSON(w, http.StatusOK, map[string]any{"comprobantes": out})
}

func (a *API) listarGuias(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tipo := q.Get("tipo")
	if tipo != "" && !dominio.EsGuia(tipo) {
		responderError(w, http.StatusBadRequest, "tipo de guía inválido (09 o 31)", nil)
		return
	}
	limite, _ := strconv.Atoi(q.Get("limite"))
	regs, err := a.Almacen.ListarComprobantes(r.Context(), empresaDe(r), almacen.Filtro{
		Estado: q.Get("estado"), Tipo: tipo, SoloGuias: tipo == "", Limite: limite,
	})
	if err != nil {
		a.errorInterno(w, r, err)
		return
	}
	out := make([]vistaComprobante, 0, len(regs))
	for _, reg := range regs {
		out = append(out, vista(reg))
	}
	responderJSON(w, http.StatusOK, map[string]any{"guias": out})
}

func (a *API) archivo(cual string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := idValido(w, r)
		if !ok {
			return
		}
		data, nombre, err := a.Almacen.Archivo(r.Context(), empresaDe(r), id, cual)
		if errors.Is(err, almacen.ErrNoEncontrado) {
			msg := "comprobante no encontrado"
			if cual == "cdr" {
				msg = "CDR no disponible (aún no hay respuesta de SUNAT)"
			}
			responderError(w, http.StatusNotFound, msg, nil)
			return
		}
		if err != nil {
			a.errorInterno(w, r, err)
			return
		}
		if cual == "xml" {
			w.Header().Set("Content-Type", "application/xml")
			w.Header().Set("Content-Disposition", `attachment; filename="`+nombre+`.xml"`)
		} else {
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", `attachment; filename="R-`+nombre+`.zip"`)
		}
		w.Write(data)
	}
}

func (a *API) pdf(w http.ResponseWriter, r *http.Request) {
	id, ok := idValido(w, r)
	if !ok {
		return
	}
	data, nombre, err := a.Servicio.PDF(r.Context(), empresaDe(r), id)
	if errors.Is(err, almacen.ErrNoEncontrado) {
		responderError(w, http.StatusNotFound, "comprobante no encontrado", nil)
		return
	}
	if err != nil {
		a.errorInterno(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `inline; filename="`+nombre+`.pdf"`)
	w.Write(data)
}

func (a *API) anular(w http.ResponseWriter, r *http.Request) {
	id, ok := idValido(w, r)
	if !ok {
		return
	}
	var cuerpo struct {
		Motivo string `json:"motivo"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&cuerpo); err != nil {
		responderError(w, http.StatusBadRequest, `cuerpo inválido; se espera {"motivo": "..."}`, nil)
		return
	}
	lote, err := a.Servicio.Anular(r.Context(), empresaDe(r), id, cuerpo.Motivo)
	var ev *servicio.ErrValidacion
	var ec *almacen.ErrConflicto
	switch {
	case errors.Is(err, almacen.ErrNoEncontrado):
		responderError(w, http.StatusNotFound, "comprobante no encontrado", nil)
	case errors.As(err, &ev):
		responderError(w, http.StatusUnprocessableEntity, "anulación inválida", detalles(ev.Err))
	case errors.As(err, &ec):
		responderError(w, http.StatusConflict, ec.Msg, nil)
	case err != nil:
		a.errorInterno(w, r, err)
	default:
		w.Header().Set("Location", "/v1/anulaciones/"+lote.ID)
		responderJSON(w, http.StatusAccepted, vistaDeLote(lote))
	}
}

func (a *API) obtenerAnulacion(w http.ResponseWriter, r *http.Request) {
	id, ok := idValido(w, r)
	if !ok {
		return
	}
	lote, err := a.Almacen.ObtenerLote(r.Context(), empresaDe(r), id)
	if errors.Is(err, almacen.ErrNoEncontrado) {
		responderError(w, http.StatusNotFound, "anulación no encontrada", nil)
		return
	}
	if err != nil {
		a.errorInterno(w, r, err)
		return
	}
	responderJSON(w, http.StatusOK, vistaDeLote(lote))
}

func (a *API) reintentar(w http.ResponseWriter, r *http.Request) {
	id, ok := idValido(w, r)
	if !ok {
		return
	}
	reg, err := a.Almacen.Reintentar(r.Context(), empresaDe(r), id)
	if errors.Is(err, almacen.ErrNoEncontrado) {
		responderError(w, http.StatusNotFound, "comprobante no encontrado", nil)
		return
	}
	if err != nil {
		responderError(w, http.StatusConflict, err.Error(), nil)
		return
	}
	responderJSON(w, http.StatusAccepted, vista(reg))
}

// ---------- respuestas ----------

type vistaSunat struct {
	Codigo      string   `json:"codigo"`
	Descripcion string   `json:"descripcion"`
	Notas       []string `json:"notas,omitempty"`
}

type vistaComprobante struct {
	ID           string            `json:"id"`
	Tipo         string            `json:"tipo"`
	Serie        string            `json:"serie"`
	Numero       int64             `json:"numero"`
	Documento    string            `json:"documento"`
	FechaEmision string            `json:"fecha_emision"`
	Cliente      map[string]string `json:"cliente"`
	Moneda       string            `json:"moneda,omitempty"` // vacío en guías
	Total        string            `json:"total,omitempty"`  // vacío en guías
	Hash         string            `json:"hash"`
	Estado       string            `json:"estado"`
	Ticket       *string           `json:"ticket,omitempty"` // guías: ticket de SUNAT
	Intentos     int               `json:"intentos"`
	UltimoError  *string           `json:"ultimo_error,omitempty"`
	Sunat        *vistaSunat       `json:"sunat,omitempty"`
	Anulacion    *vistaAnulacion   `json:"anulacion,omitempty"`
	Enlaces      map[string]string `json:"enlaces"`
	Creado       time.Time         `json:"creado"`
	Actualizado  time.Time         `json:"actualizado"`
}

func vista(r *almacen.Registro) vistaComprobante {
	base := "/v1/comprobantes/" + r.ID
	if dominio.EsGuia(r.Tipo) {
		base = "/v1/guias/" + r.ID
	}
	v := vistaComprobante{
		ID: r.ID, Tipo: r.Tipo, Serie: r.Serie, Numero: r.Numero, Documento: r.Documento(),
		FechaEmision: r.FechaEmision, Moneda: r.Moneda, Total: r.Total, Hash: r.Hash,
		Estado: r.Estado, Ticket: r.Ticket, Intentos: r.Intentos, Creado: r.Creado, Actualizado: r.Actualizado,
		Cliente: map[string]string{"tipo_doc": r.ClienteTipoDoc, "num_doc": r.ClienteNumDoc, "razon_social": r.ClienteNombre},
		Enlaces: map[string]string{"self": base, "xml": base + "/xml", "pdf": base + "/pdf"},
	}
	if r.Estado == almacen.EstadoError || r.Estado == almacen.EstadoPendiente {
		v.UltimoError = r.UltimoError
	}
	if r.SunatCodigo != nil {
		v.Sunat = &vistaSunat{Codigo: *r.SunatCodigo, Notas: r.SunatNotas}
		if r.SunatDescripcion != nil {
			v.Sunat.Descripcion = *r.SunatDescripcion
		}
	}
	if r.TieneCDR {
		v.Enlaces["cdr"] = base + "/cdr"
	}
	if r.AnulacionEstado != nil {
		v.Anulacion = &vistaAnulacion{Estado: *r.AnulacionEstado}
		if r.AnulacionMotivo != nil {
			v.Anulacion.Motivo = *r.AnulacionMotivo
		}
		if r.AnulacionLote != nil {
			v.Anulacion.ID = *r.AnulacionLote
			v.Enlaces["anulacion"] = "/v1/anulaciones/" + *r.AnulacionLote
		}
	}
	return v
}

type vistaAnulacion struct {
	ID     string `json:"id,omitempty"`
	Estado string `json:"estado"` // solicitada, anulado o rechazada
	Motivo string `json:"motivo,omitempty"`
}

type vistaLote struct {
	ID              string      `json:"id"`
	Tipo            string      `json:"tipo"` // RA (comunicación de baja) o RC (resumen diario)
	Identificador   string      `json:"identificador"`
	FechaGeneracion string      `json:"fecha_generacion"`
	FechaReferencia string      `json:"fecha_referencia"`
	Estado          string      `json:"estado"`
	Ticket          *string     `json:"ticket,omitempty"`
	Intentos        int         `json:"intentos"`
	UltimoError     *string     `json:"ultimo_error,omitempty"`
	Sunat           *vistaSunat `json:"sunat,omitempty"`
	Comprobantes    []string    `json:"comprobantes"`
	Creado          time.Time   `json:"creado"`
	Actualizado     time.Time   `json:"actualizado"`
}

func vistaDeLote(l *almacen.Lote) vistaLote {
	v := vistaLote{ID: l.ID, Tipo: l.Tipo, Identificador: l.Identificador(), FechaGeneracion: l.FechaGeneracion,
		FechaReferencia: l.FechaReferencia, Estado: l.Estado, Ticket: l.Ticket, Intentos: l.Intentos,
		UltimoError: l.UltimoError, Comprobantes: l.Comprobantes, Creado: l.Creado, Actualizado: l.Actualizado}
	if l.SunatCodigo != nil {
		v.Sunat = &vistaSunat{Codigo: *l.SunatCodigo, Notas: l.SunatNotas}
		if l.SunatDescripcion != nil {
			v.Sunat.Descripcion = *l.SunatDescripcion
		}
	}
	return v
}

func detalles(err error) []string {
	var out []string
	for _, l := range strings.Split(err.Error(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func responderJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func responderError(w http.ResponseWriter, status int, msg string, det []string) {
	cuerpo := map[string]any{"error": msg}
	if len(det) > 0 {
		cuerpo["detalles"] = det
	}
	responderJSON(w, status, cuerpo)
}

func (a *API) errorInterno(w http.ResponseWriter, r *http.Request, err error) {
	a.Log.Error("error interno", "ruta", r.URL.Path, "error", err)
	responderError(w, http.StatusInternalServerError, "error interno", nil)
}
