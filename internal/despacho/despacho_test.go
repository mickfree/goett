package despacho_test

import (
	"context"
	"errors"
	"testing"

	"github.com/shopspring/decimal"

	"goett/internal/almacen"
	"goett/internal/despacho"
	"goett/internal/dominio"
	"goett/internal/pruebasbd"
	"goett/internal/sunat"
)

// sunatFalso devuelve una respuesta fija.
type sunatFalso struct {
	cdr *sunat.CDR
	err error
}

func (s sunatFalso) EnviarComprobante(context.Context, string, []byte) (*sunat.CDR, error) {
	return s.cdr, s.err
}

func encolar(t *testing.T, a *almacen.Almacen, emp string) string {
	t.Helper()
	c := &dominio.Comprobante{Tipo: "01", Serie: "F001", FechaEmision: "2026-11-09", Moneda: "PEN",
		Cliente: dominio.Cliente{TipoDoc: "6", NumDoc: "20100070970", RazonSocial: "CLIENTE"}}
	c.Totales.Total = decimal.NewFromInt(118)
	r, _, err := a.CrearComprobante(context.Background(), almacen.NuevoComprobante{
		EmpresaID: emp, Comprobante: c,
		Firmar: func(c *dominio.Comprobante) (*almacen.Firmado, error) {
			return &almacen.Firmado{NombreArchivo: c.NombreArchivo(), Hash: "h", XML: []byte("<x/>")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r.ID
}

func TestDespacho(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_despacho")
	emp := pruebasbd.CrearEmpresa(t, a, "20000000001")
	ctx := context.Background()

	casos := []struct {
		nombre     string
		respuesta  sunatFalso
		estado     string
		codigo     string
		reintentar bool
	}{
		{"aceptado", sunatFalso{cdr: &sunat.CDR{Codigo: "0", Descripcion: "aceptada", ZIP: []byte("cdr")}}, almacen.EstadoAceptado, "0", false},
		{"observado", sunatFalso{cdr: &sunat.CDR{Codigo: "4252", Descripcion: "obs", ZIP: []byte("cdr")}}, almacen.EstadoObservado, "4252", false},
		{"rechazado por CDR", sunatFalso{cdr: &sunat.CDR{Codigo: "2017", Descripcion: "rechazo", ZIP: []byte("cdr")}}, almacen.EstadoRechazado, "2017", false},
		{"rechazado por fault", sunatFalso{err: &sunat.ErrorSunat{Codigo: "2800", Mensaje: "tipo doc"}}, almacen.EstadoRechazado, "2800", false},
		{"excepción", sunatFalso{err: &sunat.ErrorSunat{Codigo: "0111", Mensaje: "sin perfil"}}, almacen.EstadoError, "0111", false},
		{"falla del servicio", sunatFalso{err: &sunat.ErrorHTTP{Status: 503}}, almacen.EstadoPendiente, "", true},
		{"error de red", sunatFalso{err: errors.New("timeout")}, almacen.EstadoPendiente, "", true},
	}
	for _, tc := range casos {
		t.Run(tc.nombre, func(t *testing.T) {
			id := encolar(t, a, emp)
			d := &despacho.Despachador{Almacen: a,
				NuevoEnviador: func(*almacen.Empresa) despacho.Enviador { return tc.respuesta }}
			hubo, err := d.ProcesarUno(ctx)
			if err != nil || !hubo {
				t.Fatalf("procesar: %v %v", hubo, err)
			}
			r, err := a.ObtenerComprobante(ctx, emp, id)
			if err != nil {
				t.Fatal(err)
			}
			if r.Estado != tc.estado {
				t.Fatalf("estado %s, se esperaba %s", r.Estado, tc.estado)
			}
			if tc.codigo != "" && (r.SunatCodigo == nil || *r.SunatCodigo != tc.codigo) {
				t.Fatalf("código %v, se esperaba %s", r.SunatCodigo, tc.codigo)
			}
			if tc.reintentar {
				if r.UltimoError == nil || r.ProximoIntento.Before(r.Actualizado) {
					t.Fatalf("debió reprogramarse a futuro: %+v", r)
				}
				// Lo saca de la cola para el siguiente caso.
				a.RegistrarResultado(ctx, id, almacen.Resultado{Estado: almacen.EstadoError, Codigo: "X"})
			}
		})
	}
}

func TestIntentosAgotados(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_despacho_max")
	emp := pruebasbd.CrearEmpresa(t, a, "20000000001")
	ctx := context.Background()
	id := encolar(t, a, emp)
	d := &despacho.Despachador{Almacen: a, MaxIntentos: 1,
		NuevoEnviador: func(*almacen.Empresa) despacho.Enviador { return sunatFalso{err: errors.New("caído")} }}
	if _, err := d.ProcesarUno(ctx); err != nil {
		t.Fatal(err)
	}
	r, _ := a.ObtenerComprobante(ctx, emp, id)
	if r.Estado != almacen.EstadoError {
		t.Fatalf("estado %s, se esperaba error", r.Estado)
	}
	// Reintentar manualmente lo devuelve a la cola.
	r, err := a.Reintentar(ctx, emp, id)
	if err != nil || r.Estado != almacen.EstadoPendiente {
		t.Fatalf("reintentar: %v %v", r, err)
	}
}
