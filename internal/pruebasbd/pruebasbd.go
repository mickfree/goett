// Package pruebasbd ayuda a las pruebas de integración: crea un esquema limpio
// en PostgreSQL por paquete de pruebas. Si GOETT_TEST_DB_URL no está definida,
// las pruebas se omiten.
package pruebasbd

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"goett/internal/almacen"
	"goett/internal/dominio"
	"goett/internal/secreto"
)

func Abrir(t *testing.T, esquema string) *almacen.Almacen {
	t.Helper()
	url := testingURL()
	if url == "" {
		t.Skip("GOETT_TEST_DB_URL no definida; se omite la prueba de integración")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DROP SCHEMA IF EXISTS ` + esquema + ` CASCADE`,
		`CREATE SCHEMA ` + esquema,
	} {
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	conn.Close(ctx)

	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	cif, _ := secreto.Nuevo(secreto.NuevaClave())
	a, err := almacen.Abrir(ctx, url+sep+"search_path="+esquema, cif)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Cerrar)
	if _, err := a.Migrar(ctx); err != nil {
		t.Fatal(err)
	}
	return a
}

// CrearEmpresa registra una empresa de prueba y devuelve su ID.
func CrearEmpresa(t *testing.T, a *almacen.Almacen, ruc string) string {
	t.Helper()
	id, err := a.CrearEmpresa(context.Background(), almacen.EmpresaNueva{
		Emisor:     dominio.Emisor{RUC: ruc, RazonSocial: "EMPRESA " + ruc},
		Ambiente:   "beta",
		SolUsuario: "20000000001MODDATOS", SolClave: "moddatos",
		CertPFX: []byte("pfx"), CertClave: "x",
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}
