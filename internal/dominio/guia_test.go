package dominio

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ahoraGuia = time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)

func cargarGuia(t *testing.T, nombre string) *Guia {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "guias", nombre))
	if err != nil {
		t.Fatal(err)
	}
	var g Guia
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	return &g
}

func TestGuiasDeEjemplo(t *testing.T) {
	archivos, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "guias", "*.json"))
	if len(archivos) == 0 {
		t.Fatal("no hay guías de ejemplo")
	}
	for _, ruta := range archivos {
		g := cargarGuia(t, filepath.Base(ruta))
		if err := g.Preparar(ahoraGuia); err != nil {
			t.Errorf("%s: %v", filepath.Base(ruta), err)
		}
	}
}

func TestGuiaDefaults(t *testing.T) {
	g := cargarGuia(t, "remitente-privado.json")
	if err := g.Preparar(ahoraGuia); err != nil {
		t.Fatal(err)
	}
	if g.FechaEmision != "2026-12-09" || g.HoraEmision != "10:00:00" {
		t.Errorf("fecha/hora de Lima: %s %s", g.FechaEmision, g.HoraEmision)
	}
	if g.Traslado.FechaInicio != g.FechaEmision || g.Traslado.DescripcionMotivo != "Venta" {
		t.Errorf("traslado: %+v", g.Traslado)
	}
	if g.Vehiculos[0].Placa != "ABC123" {
		t.Errorf("la placa debe ir sin guion (SUNAT error 2567): %s", g.Vehiculos[0].Placa)
	}
	if g.Documentos[0].EmisorRUC != g.Emisor.RUC {
		t.Errorf("el emisor del documento relacionado debe ser el de la guía por defecto")
	}
}

func TestGuiaValidaciones(t *testing.T) {
	casos := []struct {
		nombre, archivo string
		cambiar         func(g *Guia)
		error           string
	}{
		{"serie de factura", "remitente-privado.json", func(g *Guia) { g.Serie = "F001" }, "series T"},
		{"serie remitente en transportista", "transportista.json", func(g *Guia) { g.Serie = "T001" }, "series V"},
		{"inicio antes de la emisión", "remitente-privado.json", func(g *Guia) { g.Traslado.FechaInicio = "2026-12-01" }, "anterior a la emisión"},
		{"privado sin vehículo", "remitente-privado.json", func(g *Guia) { g.Vehiculos = nil }, "al menos un vehículo"},
		{"público sin transportista", "remitente-publico.json", func(g *Guia) { g.Transportista = nil }, "bloque \"transportista\""},
		{"motivo 13 sin descripción", "remitente-privado.json", func(g *Guia) { g.Traslado.Motivo = "13"; g.Traslado.DescripcionMotivo = "" }, "motivo 13"},
		{"motivo 04 a otro destinatario", "remitente-establecimientos.json", func(g *Guia) { g.Destinatario.NumDoc = "20100070970" }, "mismo emisor"},
		{"RUC con dígito verificador errado", "remitente-privado.json", func(g *Guia) { g.Destinatario.NumDoc = "20100070971" }, "RUC \"20100070971\" inválido"},
		{"transportista sin remitente", "transportista.json", func(g *Guia) { g.Remitente = nil }, "bloque \"remitente\""},
		{"transportista con motivo", "transportista.json", func(g *Guia) { g.Traslado.Motivo = "01" }, "no lleva traslado.motivo"},
		{"licencia inválida", "remitente-privado.json", func(g *Guia) { g.Conductores[0].Licencia = "123" }, "licencia"},
		{"indicador desconocido", "remitente-privado.json", func(g *Guia) { g.Traslado.Indicadores = []string{"x"} }, "indicador \"x\""},
	}
	for _, tc := range casos {
		t.Run(tc.nombre, func(t *testing.T) {
			g := cargarGuia(t, tc.archivo)
			tc.cambiar(g)
			err := g.Preparar(ahoraGuia)
			if err == nil || !strings.Contains(err.Error(), tc.error) {
				t.Fatalf("se esperaba error con %q, se obtuvo %v", tc.error, err)
			}
		})
	}
}

func TestRUCValido(t *testing.T) {
	for ruc, ok := range map[string]bool{
		"20000000001": true, "20100070970": true, "20100128056": true, "20131312955": true,
		"20601234567": false, "10456789012": false, "2010007097": false, "30100070970": false,
	} {
		if RUCValido(ruc) != ok {
			t.Errorf("RUCValido(%s) = %v", ruc, !ok)
		}
	}
}

func TestReemplazarRUC(t *testing.T) {
	g := cargarGuia(t, "remitente-establecimientos.json")
	g.Emisor.RUC = "20601234567"
	g.Destinatario.NumDoc, g.Partida.RUC, g.Llegada.RUC = "20601234567", "20601234567", "20601234567"
	g.ReemplazarRUC("20000000001")
	if g.Emisor.RUC != "20000000001" || g.Destinatario.NumDoc != "20000000001" || g.Partida.RUC != "20000000001" || g.Llegada.RUC != "20000000001" {
		t.Fatalf("RUC no reemplazado: %+v", g)
	}
	if err := g.Preparar(ahoraGuia); err != nil {
		t.Fatal(err)
	}
}
