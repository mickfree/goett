package almacen_test

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"goett/internal/almacen"
	"goett/internal/dominio"
	"goett/internal/pruebasbd"
)

func nuevo(empresaID, serie, idem string) almacen.NuevoComprobante {
	c := &dominio.Comprobante{
		Tipo: "01", Serie: serie, FechaEmision: "2026-11-09", Moneda: "PEN",
		Cliente: dominio.Cliente{TipoDoc: "6", NumDoc: "20100070970", RazonSocial: "CLIENTE"},
	}
	c.Totales.Total = decimal.RequireFromString("118")
	return almacen.NuevoComprobante{
		EmpresaID: empresaID, IdempotencyKey: idem, Comprobante: c,
		Firmar: func(c *dominio.Comprobante) (*almacen.Firmado, error) {
			return &almacen.Firmado{NombreArchivo: c.NombreArchivo(), Hash: "h", XML: []byte("<x/>")}, nil
		},
	}
}

// 40 emisiones simultáneas en la misma serie deben recibir 1..40 sin repetir ni saltar.
func TestCorrelativosConcurrentes(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_almacen_corr")
	emp := pruebasbd.CrearEmpresa(t, a, "20000000001")
	ctx := context.Background()

	const n = 40
	var mu sync.Mutex
	var numeros []int
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, _, err := a.CrearComprobante(ctx, nuevo(emp, "F001", ""))
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			numeros = append(numeros, int(r.Numero))
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Ints(numeros)
	for i, num := range numeros {
		if num != i+1 {
			t.Fatalf("numeración con huecos o repetidos: %v", numeros)
		}
	}
	// Otra serie empieza en 1.
	r, _, err := a.CrearComprobante(ctx, nuevo(emp, "F002", ""))
	if err != nil || r.Numero != 1 {
		t.Fatalf("serie F002: número %v, err %v", r, err)
	}
}

func TestFalloAlFirmarNoConsumeNumero(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_almacen_fallo")
	emp := pruebasbd.CrearEmpresa(t, a, "20000000001")
	ctx := context.Background()

	malo := nuevo(emp, "F001", "")
	malo.Firmar = func(*dominio.Comprobante) (*almacen.Firmado, error) { return nil, errors.New("falla") }
	if _, _, err := a.CrearComprobante(ctx, malo); err == nil {
		t.Fatal("se esperaba error")
	}
	r, _, err := a.CrearComprobante(ctx, nuevo(emp, "F001", ""))
	if err != nil || r.Numero != 1 {
		t.Fatalf("tras un fallo el siguiente debe ser 1: %v %v", r, err)
	}
}

func TestIdempotenciaYAislamiento(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_almacen_idem")
	empA := pruebasbd.CrearEmpresa(t, a, "20000000001")
	empB := pruebasbd.CrearEmpresa(t, a, "20000000002")
	ctx := context.Background()

	r1, existente, err := a.CrearComprobante(ctx, nuevo(empA, "F001", "pedido-123"))
	if err != nil || existente {
		t.Fatal(err, existente)
	}
	r2, existente, err := a.CrearComprobante(ctx, nuevo(empA, "F001", "pedido-123"))
	if err != nil || !existente || r2.ID != r1.ID {
		t.Fatalf("la misma clave debe devolver el mismo comprobante: %v %v %v", r2, existente, err)
	}
	r3, _, _ := a.CrearComprobante(ctx, nuevo(empA, "F001", "pedido-124"))
	if r3.Numero != 2 {
		t.Fatalf("la repetición no debe consumir número: obtuvo %d", r3.Numero)
	}
	// La misma clave en otra empresa es independiente.
	rB, existente, _ := a.CrearComprobante(ctx, nuevo(empB, "F001", "pedido-123"))
	if existente || rB.Numero != 1 {
		t.Fatalf("empresa B: %v %v", rB, existente)
	}
	// Una empresa no puede ver comprobantes de otra.
	if _, err := a.ObtenerComprobante(ctx, empB, r1.ID); !errors.Is(err, almacen.ErrNoEncontrado) {
		t.Fatalf("aislamiento roto: %v", err)
	}
}

func TestAPIKeys(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_almacen_keys")
	emp := pruebasbd.CrearEmpresa(t, a, "20000000001")
	ctx := context.Background()
	clave, err := a.CrearAPIKey(ctx, emp, "prueba")
	if err != nil {
		t.Fatal(err)
	}
	if id, err := a.Autenticar(ctx, clave); err != nil || id != emp {
		t.Fatalf("autenticar: %v %v", id, err)
	}
	if _, err := a.Autenticar(ctx, clave+"x"); !errors.Is(err, almacen.ErrNoAutorizado) {
		t.Fatalf("clave falsa aceptada: %v", err)
	}
	e, err := a.ObtenerEmpresa(ctx, emp)
	if err != nil || e.SolClave != "moddatos" {
		t.Fatalf("secretos: %v %v", e, err)
	}
}

func TestColaRecuperaColgados(t *testing.T) {
	a := pruebasbd.Abrir(t, "prueba_almacen_cola")
	emp := pruebasbd.CrearEmpresa(t, a, "20000000001")
	ctx := context.Background()
	if _, _, err := a.CrearComprobante(ctx, nuevo(emp, "F001", "")); err != nil {
		t.Fatal(err)
	}
	tr, err := a.TomarTrabajo(ctx)
	if err != nil || tr == nil || tr.Intentos != 1 {
		t.Fatalf("tomar: %v %v", tr, err)
	}
	if otro, _ := a.TomarTrabajo(ctx); otro != nil {
		t.Fatal("un trabajo en curso no debe tomarse dos veces")
	}
	n, err := a.RecuperarColgados(ctx, -time.Second) // todo lo "enviando" cuenta como colgado
	if err != nil || n != 1 {
		t.Fatalf("recuperar: %d %v", n, err)
	}
	if tr, _ := a.TomarTrabajo(ctx); tr == nil || tr.Intentos != 2 {
		t.Fatalf("debió volver a la cola: %v", tr)
	}
}
