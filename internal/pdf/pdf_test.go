package pdf

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"goett/internal/dominio"
)

func TestMiles(t *testing.T) {
	casos := map[string]string{"0": "0.00", "999.5": "999.50", "1270.27": "1,270.27", "1234567.891": "1,234,567.89", "-1500": "-1,500.00"}
	for in, want := range casos {
		if got := miles(decimal.RequireFromString(in), 2); got != want {
			t.Errorf("%s: %s, se esperaba %s", in, got, want)
		}
	}
}

func TestContenidoQR(t *testing.T) {
	c := &dominio.Comprobante{Tipo: "01", Serie: "F001", Numero: 7, FechaEmision: "2026-11-09",
		Emisor: dominio.Emisor{RUC: "20000000001"}, Cliente: dominio.Cliente{TipoDoc: "6", NumDoc: "20100070970"}}
	c.Totales.IGV = decimal.RequireFromString("18")
	c.Totales.Total = decimal.RequireFromString("118")
	want := "20000000001|01|F001|7|18.00|118.00|2026-11-09|6|20100070970|abc=|"
	if got := ContenidoQR(c, "abc="); got != want {
		t.Errorf("%q, se esperaba %q", got, want)
	}
}

// Genera el PDF de todos los casos de prueba. Con GOETT_PDF_DIR se guardan para revisarlos.
func TestGenerarCasos(t *testing.T) {
	archivos, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "casos", "*.json"))
	if len(archivos) == 0 {
		t.Fatal("no se encontraron casos")
	}
	for _, ruta := range archivos {
		data, err := os.ReadFile(ruta)
		if err != nil {
			t.Fatal(err)
		}
		var c dominio.Comprobante
		if err := json.Unmarshal(data, &c); err != nil {
			t.Fatal(err)
		}
		if err := c.Calcular(time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)); err != nil {
			t.Fatalf("%s: %v", ruta, err)
		}
		out, err := Generar(&c, "vIXwWY/kUlHmn2qBo9KPIUBrfjBRdGMhgT4ogK9VFHI=", Opciones{Beta: true})
		if err != nil {
			t.Fatalf("%s: %v", ruta, err)
		}
		if !bytes.HasPrefix(out, []byte("%PDF-")) || len(out) < 2000 {
			t.Fatalf("%s: PDF inválido (%d bytes)", ruta, len(out))
		}
		if dir := os.Getenv("GOETT_PDF_DIR"); dir != "" {
			os.WriteFile(filepath.Join(dir, c.NombreArchivo()+".pdf"), out, 0o644)
		}
	}
}

// Genera el PDF de las guías de ejemplo, con y sin QR (el QR llega en el CDR).
func TestGenerarGuias(t *testing.T) {
	archivos, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "guias", "*.json"))
	if len(archivos) == 0 {
		t.Fatal("no se encontraron guías")
	}
	for _, ruta := range archivos {
		data, err := os.ReadFile(ruta)
		if err != nil {
			t.Fatal(err)
		}
		var g dominio.Guia
		if err := json.Unmarshal(data, &g); err != nil {
			t.Fatal(err)
		}
		if err := g.Preparar(time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)); err != nil {
			t.Fatalf("%s: %v", ruta, err)
		}
		for _, enlace := range []string{"", "https://e-factura.sunat.gob.pe/v1/contribuyente/gre/comprobantes/descargaqr?hashqr=abc"} {
			out, err := GenerarGuia(&g, "vIXwWY/kUlHmn2qBo9KPIUBrfjBRdGMhgT4ogK9VFHI=", enlace, Opciones{Beta: true})
			if err != nil {
				t.Fatalf("%s: %v", ruta, err)
			}
			if !bytes.HasPrefix(out, []byte("%PDF-")) || len(out) < 2000 {
				t.Fatalf("%s: PDF inválido (%d bytes)", ruta, len(out))
			}
			if dir := os.Getenv("GOETT_PDF_DIR"); dir != "" && enlace != "" {
				os.WriteFile(filepath.Join(dir, g.NombreArchivo()+".pdf"), out, 0o644)
			}
		}
	}
}
