package despacho_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"goett/internal/almacen"
	"goett/internal/despacho"
	"goett/internal/pruebasbd"
	"goett/internal/sunat"
)

// erpFalso recibe webhooks y verifica la firma.
type erpFalso struct {
	mu       sync.Mutex
	secreto  string
	eventos  []map[string]any
	fallar   int // responde 500 las primeras N veces
	firmasOK bool
}

func (e *erpFalso) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cuerpo, _ := io.ReadAll(r.Body)
	ts, _ := strconv.ParseInt(r.Header.Get("X-Goett-Timestamp"), 10, 64)
	e.firmasOK = r.Header.Get("X-Goett-Firma") == "sha256="+despacho.FirmarWebhook(e.secreto, ts, cuerpo)
	if e.fallar > 0 {
		e.fallar--
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var ev map[string]any
	json.Unmarshal(cuerpo, &ev)
	e.eventos = append(e.eventos, ev)
}

// resumenFalso simula sendSummary + getStatus: primero "en proceso", luego la respuesta.
type resumenFalso struct {
	consultas int
	final     *sunat.EstadoTicket
	errEnvio  error
}

func (r *resumenFalso) EnviarResumen(context.Context, string, []byte) (string, error) {
	if r.errEnvio != nil {
		return "", r.errEnvio
	}
	return "1790000000001", nil
}

func (r *resumenFalso) ConsultarTicket(context.Context, string) (*sunat.EstadoTicket, error) {
	r.consultas++
	if r.consultas == 1 {
		return &sunat.EstadoTicket{Codigo: sunat.TicketEnProceso}, nil
	}
	return r.final, nil
}

func nuevoLote(empresaID, compID string) almacen.NuevoLote {
	return almacen.NuevoLote{
		EmpresaID: empresaID, ComprobanteID: compID, Motivo: "ERROR EN RUC", Tipo: "RA",
		FechaGeneracion: "2026-11-09", FechaReferencia: "2026-11-09",
		Firmar: func(corr int) (*almacen.Firmado, error) {
			return &almacen.Firmado{NombreArchivo: "20000000001-RA-20261109-" + strconv.Itoa(corr), Hash: "h", XML: []byte("<x/>")}, nil
		},
	}
}

func TestAnulacionConWebhook(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_anulacion")
	emp := pruebasbd.CrearEmpresa(t, a, "20000000001")
	ctx := context.Background()

	erp := &erpFalso{fallar: 1}
	srv := httptest.NewServer(erp)
	defer srv.Close()
	secreto, err := a.ConfigurarWebhook(ctx, emp, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	erp.secreto = secreto

	resumen := &resumenFalso{final: &sunat.EstadoTicket{Codigo: "0",
		CDR: &sunat.CDR{Codigo: "0", Descripcion: "La Comunicacion de baja ha sido aceptada", ZIP: []byte("cdr")}}}
	d := &despacho.Despachador{Almacen: a, EsperaTicket: time.Nanosecond,
		NuevoEnviador: func(*almacen.Empresa) despacho.Enviador {
			return sunatFalso{cdr: &sunat.CDR{Codigo: "0", Descripcion: "aceptada", ZIP: []byte("cdr")}}
		},
		NuevoClienteResumen: func(*almacen.Empresa) despacho.ClienteResumen { return resumen }}

	// 1. Emitir y enviar: queda aceptado y se encola el evento comprobante.aceptado.
	id := encolar(t, a, emp)
	// No se puede anular mientras no esté aceptado.
	var ec *almacen.ErrConflicto
	if _, err := a.CrearLote(ctx, nuevoLote(emp, id)); !errors.As(err, &ec) {
		t.Fatalf("se esperaba conflicto al anular un pendiente: %v", err)
	}
	if _, err := d.ProcesarUno(ctx); err != nil {
		t.Fatal(err)
	}

	// 2. Webhook: el primer intento falla (500) y se reprograma; luego se entrega.
	if hubo, err := d.EntregarEvento(ctx); err != nil || !hubo {
		t.Fatalf("entregar: %v %v", hubo, err)
	}
	if len(erp.eventos) != 0 {
		t.Fatal("el primer intento debía fallar")
	}
	if hubo, _ := d.EntregarEvento(ctx); hubo {
		t.Fatal("el reintento no debe salir antes de su espera")
	}

	// 3. Anular: crea el lote RA-20261109-1 y marca la anulación como solicitada.
	lote, err := a.CrearLote(ctx, nuevoLote(emp, id))
	if err != nil {
		t.Fatal(err)
	}
	if lote.Identificador() != "RA-20261109-1" || lote.Estado != almacen.LotePendiente {
		t.Fatalf("lote: %s %s", lote.Identificador(), lote.Estado)
	}
	if _, err := a.CrearLote(ctx, nuevoLote(emp, id)); !errors.As(err, &ec) {
		t.Fatalf("se esperaba conflicto al anular dos veces: %v", err)
	}

	// 4. Enviar (ticket), consultar (98, en proceso), consultar (0, aceptado).
	for paso := 1; paso <= 3; paso++ {
		time.Sleep(5 * time.Millisecond)
		if hubo, err := d.ProcesarLote(ctx); err != nil || !hubo {
			t.Fatalf("paso %d: %v %v", paso, hubo, err)
		}
	}
	lote, _ = a.ObtenerLote(ctx, emp, lote.ID)
	if lote.Estado != almacen.LoteAceptado || lote.Ticket == nil || *lote.Ticket != "1790000000001" {
		t.Fatalf("lote final: %+v", lote)
	}
	r, _ := a.ObtenerComprobante(ctx, emp, id)
	if r.AnulacionEstado == nil || *r.AnulacionEstado != "anulado" {
		t.Fatalf("anulación: %v", r.AnulacionEstado)
	}

	// 5. Se entrega anulacion.aceptada. (El reintento de comprobante.aceptado
	//    se fuerza adelantando su próxima fecha.)
	if hubo, err := d.EntregarEvento(ctx); err != nil || !hubo {
		t.Fatalf("entregar anulación: %v %v", hubo, err)
	}
	if len(erp.eventos) != 1 || erp.eventos[0]["evento"] != "anulacion.aceptada" || !erp.firmasOK {
		t.Fatalf("eventos recibidos: %v (firma ok: %v)", erp.eventos, erp.firmasOK)
	}
	datos := erp.eventos[0]["datos"].(map[string]any)
	comp := datos["comprobante"].(map[string]any)
	if comp["documento"] != "F001-1" || comp["anulacion"].(map[string]any)["estado"] != "anulado" {
		t.Fatalf("datos del evento: %v", datos)
	}
}

func TestAnulacionRechazada(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_anulacion_rech")
	emp := pruebasbd.CrearEmpresa(t, a, "20000000001")
	ctx := context.Background()
	d := &despacho.Despachador{Almacen: a, EsperaTicket: time.Nanosecond,
		NuevoEnviador: func(*almacen.Empresa) despacho.Enviador {
			return sunatFalso{cdr: &sunat.CDR{Codigo: "0", ZIP: []byte("cdr")}}
		},
		NuevoClienteResumen: func(*almacen.Empresa) despacho.ClienteResumen {
			return &resumenFalso{errEnvio: &sunat.ErrorSunat{Codigo: "2375", Mensaje: "Fecha de emisión fuera de plazo"}}
		}}
	id := encolar(t, a, emp)
	d.ProcesarUno(ctx)
	lote, err := a.CrearLote(ctx, nuevoLote(emp, id))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ProcesarLote(ctx); err != nil {
		t.Fatal(err)
	}
	lote, _ = a.ObtenerLote(ctx, emp, lote.ID)
	r, _ := a.ObtenerComprobante(ctx, emp, id)
	if lote.Estado != almacen.LoteRechazado || *lote.SunatCodigo != "2375" || *r.AnulacionEstado != "rechazada" {
		t.Fatalf("lote %s, anulación %v", lote.Estado, *r.AnulacionEstado)
	}
	// Tras un rechazo se puede volver a solicitar la anulación (correlativo 2 del día).
	lote2, err := a.CrearLote(ctx, nuevoLote(emp, id))
	if err != nil || lote2.Correlativo != 2 {
		t.Fatalf("reintento de anulación: %v %v", lote2, err)
	}
}
