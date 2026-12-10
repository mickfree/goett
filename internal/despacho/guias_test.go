package despacho_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"goett/internal/almacen"
	"goett/internal/despacho"
	"goett/internal/dominio"
	"goett/internal/pruebasbd"
	"goett/internal/sunat"
)

// greFalso simula la API GRE: devuelve un ticket y luego las respuestas indicadas.
type greFalso struct {
	mu         sync.Mutex
	envios     int
	errEnvio   error
	respuestas []func() (*sunat.EstadoTicket, error)
}

func (g *greFalso) EnviarGuia(context.Context, string, []byte) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.envios++
	if g.errEnvio != nil {
		return "", g.errEnvio
	}
	return "TICKET-1", nil
}

func (g *greFalso) ConsultarGuia(context.Context, string) (*sunat.EstadoTicket, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.respuestas[0]
	if len(g.respuestas) > 1 {
		g.respuestas = g.respuestas[1:]
	}
	return r()
}

func encolarGuia(t *testing.T, a *almacen.Almacen, emp string) string {
	t.Helper()
	g := &dominio.Guia{Tipo: "09", Serie: "T001", FechaEmision: "2026-12-09",
		Destinatario: dominio.Persona{TipoDoc: "6", NumDoc: "20100070970", RazonSocial: "CLIENTE"}}
	r, _, err := a.CrearGuia(context.Background(), almacen.NuevaGuia{
		EmpresaID: emp, Guia: g,
		Firmar: func(g *dominio.Guia) (*almacen.Firmado, error) {
			return &almacen.Firmado{NombreArchivo: g.NombreArchivo(), Hash: "h", XML: []byte("<x/>")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Moneda != "" || r.Total != "" || r.Tipo != "09" {
		t.Fatalf("registro de guía inesperado: %+v", r)
	}
	return r.ID
}

// procesarHasta procesa la cola (adelantando la espera del ticket) hasta que la guía salga de pendiente.
func procesarHasta(t *testing.T, a *almacen.Almacen, d *despacho.Despachador, emp, id string) *almacen.Registro {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		if _, err := d.ProcesarUno(ctx); err != nil {
			t.Fatal(err)
		}
		r, err := a.ObtenerComprobante(ctx, emp, id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Estado != almacen.EstadoPendiente {
			return r
		}
		time.Sleep(25 * time.Millisecond) // EsperaGuia de la prueba
	}
	t.Fatal("la guía no salió de pendiente")
	return nil
}

func TestDespachoGuias(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_despacho_guias")
	emp := pruebasbd.CrearEmpresa(t, a, "20000000001")
	enProceso := func() (*sunat.EstadoTicket, error) { return &sunat.EstadoTicket{Codigo: sunat.TicketEnProceso}, nil }

	casos := []struct {
		nombre string
		gre    *greFalso
		estado string
		codigo string
	}{
		{"aceptada tras en proceso", &greFalso{respuestas: []func() (*sunat.EstadoTicket, error){enProceso, func() (*sunat.EstadoTicket, error) {
			return &sunat.EstadoTicket{Codigo: "0", CDR: &sunat.CDR{Codigo: "0", Descripcion: "ACEPTADA", ZIP: []byte("cdr")}}, nil
		}}}, almacen.EstadoAceptado, "0"},
		{"rechazada con CDR", &greFalso{respuestas: []func() (*sunat.EstadoTicket, error){func() (*sunat.EstadoTicket, error) {
			return &sunat.EstadoTicket{Codigo: "99", CDR: &sunat.CDR{Codigo: "2567", Descripcion: "placa", ZIP: []byte("cdr")}}, nil
		}}}, almacen.EstadoRechazado, "2567"},
		{"rechazada sin CDR", &greFalso{respuestas: []func() (*sunat.EstadoTicket, error){func() (*sunat.EstadoTicket, error) {
			return nil, &sunat.ErrorSunat{Codigo: "3343", Mensaje: "fecha"}
		}}}, almacen.EstadoRechazado, "3343"},
		{"credenciales", &greFalso{errEnvio: &sunat.ErrorSunat{Codigo: "GRE-TOKEN", Mensaje: "invalid_client"}}, almacen.EstadoError, "GRE-TOKEN"},
	}
	for _, tc := range casos {
		t.Run(tc.nombre, func(t *testing.T) {
			id := encolarGuia(t, a, emp)
			d := &despacho.Despachador{Almacen: a, EsperaGuia: time.Millisecond,
				NuevoClienteGRE: func(*almacen.Empresa) (despacho.ClienteGRE, error) { return tc.gre, nil }}
			r := procesarHasta(t, a, d, emp, id)
			if r.Estado != tc.estado || r.SunatCodigo == nil || *r.SunatCodigo != tc.codigo {
				t.Fatalf("estado %s código %v, se esperaba %s %s", r.Estado, r.SunatCodigo, tc.estado, tc.codigo)
			}
			if tc.gre.errEnvio == nil && (r.Ticket == nil || *r.Ticket != "TICKET-1") {
				t.Fatalf("ticket no guardado: %v", r.Ticket)
			}
			if tc.gre.envios != 1 {
				t.Fatalf("la guía se envió %d veces; debe enviarse una sola vez", tc.gre.envios)
			}
		})
	}
}

// En producción sin credenciales de API GRE, la guía queda en error (no se reintenta).
func TestGuiaSinCredencialesProduccion(t *testing.T) {
	_, err := despacho.ClienteGRESunat(&almacen.Empresa{Ambiente: "produccion", Emisor: dominio.Emisor{RUC: "20100070970"}})
	if err == nil || sunat.EsTransitorio(err) {
		t.Fatalf("se esperaba error no transitorio, se obtuvo %v", err)
	}
}
