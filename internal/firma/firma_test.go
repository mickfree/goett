package firma_test

import (
	"crypto"
	"crypto/x509"
	"testing"
	"time"

	"github.com/beevik/etree"
	dsig "github.com/russellhaering/goxmldsig"
	"github.com/shopspring/decimal"

	"goett/internal/dominio"
	"goett/internal/firma"
	"goett/internal/ubl"
)

func comprobante(t *testing.T) *dominio.Comprobante {
	t.Helper()
	c := &dominio.Comprobante{
		Tipo: dominio.TipoFactura, Serie: "F001", Numero: 1,
		Emisor:  dominio.Emisor{RUC: "20000000001", RazonSocial: "EMPRESA DE PRUEBA SAC"},
		Cliente: dominio.Cliente{TipoDoc: "6", NumDoc: "20100070970", RazonSocial: "CLIENTE SA"},
		Items: []dominio.Item{{Descripcion: "X", Cantidad: decimal.NewFromInt(1),
			ValorUnitario: decimal.NewFromInt(100), AfectacionIGV: "10"}},
	}
	if err := c.Calcular(time.Now()); err != nil {
		t.Fatal(err)
	}
	return c
}

// Firma un comprobante, lo serializa, lo vuelve a leer y valida la firma.
func TestFirmarYValidar(t *testing.T) {
	for _, h := range []crypto.Hash{crypto.SHA256, crypto.SHA1} {
		cert, err := firma.GenerarPrueba("20000000001", "PRUEBA")
		if err != nil {
			t.Fatal(err)
		}
		doc, err := ubl.Construir(comprobante(t))
		if err != nil {
			t.Fatal(err)
		}
		f := &firma.Firmador{Cert: cert, Hash: h, IDFirma: ubl.IDFirma}
		hash, err := f.Firmar(doc)
		if err != nil {
			t.Fatal(err)
		}
		if hash == "" {
			t.Fatal("hash vacío")
		}
		raw, err := doc.WriteToBytes()
		if err != nil {
			t.Fatal(err)
		}

		leido := etree.NewDocument()
		if err := leido.ReadFromBytes(raw); err != nil {
			t.Fatal(err)
		}
		vctx := dsig.NewDefaultValidationContext(&dsig.MemoryX509CertificateStore{
			Roots: []*x509.Certificate{cert.Cert},
		})
		vctx.Clock = dsig.NewFakeClockAt(time.Now())
		if _, err := vctx.Validate(leido.Root()); err != nil {
			t.Fatalf("hash %v: firma inválida: %v", h, err)
		}
	}
}

// Las notas, el resumen diario y la baja también deben quedar con firma válida.
func TestFirmarOtrosDocumentos(t *testing.T) {
	cert, err := firma.GenerarPrueba("20000000001", "PRUEBA")
	if err != nil {
		t.Fatal(err)
	}
	c := comprobante(t)
	nc := *c
	nc.Tipo, nc.Serie = dominio.TipoNotaCredito, "FC01"
	nc.Nota = &dominio.Nota{Codigo: "01", Motivo: "ANULACION", DocAfectadoTipo: "01", DocAfectado: "F001-1"}
	if err := nc.Calcular(time.Now()); err != nil {
		t.Fatal(err)
	}
	docNC, err := ubl.Construir(&nc)
	if err != nil {
		t.Fatal(err)
	}

	b := *c
	b.Tipo, b.Serie = dominio.TipoBoleta, "B001"
	if err := b.Calcular(time.Now()); err != nil {
		t.Fatal(err)
	}
	rs := &dominio.Resumen{Correlativo: 1, FechaGeneracion: b.FechaEmision, FechaReferencia: b.FechaEmision,
		Emisor: b.Emisor, Lineas: []dominio.LineaResumen{{Comprobante: &b, Estado: "1"}}}
	ba := &dominio.Baja{Correlativo: 1, FechaGeneracion: c.FechaEmision, FechaReferencia: c.FechaEmision,
		Emisor: c.Emisor, Lineas: []dominio.LineaBaja{{Tipo: "01", Serie: "F001", Numero: 1, Motivo: "ERROR"}}}
	if err := rs.Validar(); err != nil {
		t.Fatal(err)
	}
	if err := ba.Validar(); err != nil {
		t.Fatal(err)
	}

	for nombre, doc := range map[string]*etree.Document{
		"nota de crédito": docNC, "resumen": ubl.ConstruirResumen(rs), "baja": ubl.ConstruirBaja(ba),
	} {
		f := &firma.Firmador{Cert: cert, IDFirma: ubl.IDFirma}
		if _, err := f.Firmar(doc); err != nil {
			t.Fatalf("%s: %v", nombre, err)
		}
		raw, _ := doc.WriteToBytes()
		leido := etree.NewDocument()
		if err := leido.ReadFromBytes(raw); err != nil {
			t.Fatal(err)
		}
		vctx := dsig.NewDefaultValidationContext(&dsig.MemoryX509CertificateStore{Roots: []*x509.Certificate{cert.Cert}})
		if _, err := vctx.Validate(leido.Root()); err != nil {
			t.Fatalf("%s: firma inválida: %v", nombre, err)
		}
	}
}
