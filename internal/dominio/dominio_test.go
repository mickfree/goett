package dominio

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func facturaBase() *Comprobante {
	return &Comprobante{
		Tipo: TipoFactura, Serie: "F001", Numero: 1,
		Emisor:  Emisor{RUC: "20000000001", RazonSocial: "EMPRESA DE PRUEBA SAC"},
		Cliente: Cliente{TipoDoc: DocRUC, NumDoc: "20000000002", RazonSocial: "CLIENTE SAC"},
	}
}

func TestCalcularGravada(t *testing.T) {
	c := facturaBase()
	c.Items = []Item{{Descripcion: "Producto", Cantidad: dec("2"), ValorUnitario: dec("50"), AfectacionIGV: "10"}}
	if err := c.Calcular(time.Now()); err != nil {
		t.Fatal(err)
	}
	it := c.Items[0]
	checks := map[string][2]decimal.Decimal{
		"valor venta":     {it.ValorVenta, dec("100")},
		"igv ítem":        {it.IGV, dec("18")},
		"precio unitario": {it.PrecioUnitario, dec("59")},
		"gravadas":        {c.Totales.Gravadas, dec("100")},
		"igv":             {c.Totales.IGV, dec("18")},
		"total":           {c.Totales.Total, dec("118")},
	}
	for nombre, v := range checks {
		if !v[0].Equal(v[1]) {
			t.Errorf("%s = %s, se esperaba %s", nombre, v[0], v[1])
		}
	}
}

func TestCalcularMixta(t *testing.T) {
	c := facturaBase()
	c.Items = []Item{
		{Descripcion: "A", Cantidad: dec("3"), ValorUnitario: dec("10.333"), AfectacionIGV: "10"},
		{Descripcion: "B", Cantidad: dec("1"), ValorUnitario: dec("20"), AfectacionIGV: "20"},
		{Descripcion: "C", Cantidad: dec("1"), ValorUnitario: dec("5"), AfectacionIGV: "30"},
	}
	if err := c.Calcular(time.Now()); err != nil {
		t.Fatal(err)
	}
	// 3 * 10.333 = 30.999 -> 31.00 ; IGV 5.58
	if got := c.Totales.Gravadas; !got.Equal(dec("31")) {
		t.Errorf("gravadas = %s", got)
	}
	if got := c.Totales.IGV; !got.Equal(dec("5.58")) {
		t.Errorf("igv = %s", got)
	}
	if got := c.Totales.Total; !got.Equal(dec("61.58")) {
		t.Errorf("total = %s", got)
	}
}

func TestValidacion(t *testing.T) {
	c := facturaBase()
	c.Cliente.TipoDoc = DocDNI
	c.Serie = "B001"
	if err := c.Calcular(time.Now()); err == nil {
		t.Fatal("se esperaba error: factura con DNI, serie B y sin ítems")
	}
}

func TestNumeroEnLetras(t *testing.T) {
	casos := map[int64]string{
		0:       "CERO",
		1:       "UNO",
		15:      "QUINCE",
		21:      "VEINTIUNO",
		45:      "CUARENTA Y CINCO",
		100:     "CIEN",
		118:     "CIENTO DIECIOCHO",
		1000:    "MIL",
		1500:    "MIL QUINIENTOS",
		21000:   "VEINTIUN MIL",
		31000:   "TREINTA Y UN MIL",
		101001:  "CIENTO UN MIL UNO",
		1000000: "UN MILLON",
		2350400: "DOS MILLONES TRESCIENTOS CINCUENTA MIL CUATROCIENTOS",
	}
	for n, want := range casos {
		if got := NumeroEnLetras(n); got != want {
			t.Errorf("%d: %q, se esperaba %q", n, got, want)
		}
	}
}

func TestMontoEnLetras(t *testing.T) {
	got := MontoEnLetras(dec("118.05"), "PEN")
	want := "SON CIENTO DIECIOCHO CON 05/100 SOLES"
	if got != want {
		t.Errorf("%q, se esperaba %q", got, want)
	}
}

func TestCreditoConDetraccion(t *testing.T) {
	c := facturaBase()
	c.Items = []Item{{Descripcion: "Servicio", Cantidad: dec("1"), ValorUnitario: dec("2000"), AfectacionIGV: "10"}}
	c.Detraccion = &Detraccion{Codigo: "037", Porcentaje: dec("12"), Cuenta: "00-000-123456"}
	c.FechaEmision = "2026-11-09"
	c.FormaPago = FormaPago{Tipo: "credito", Cuotas: []Cuota{
		{Monto: dec("1038.50"), FechaPago: "2026-12-15"}, {Monto: dec("1038.50"), FechaPago: "2027-01-15"}}}
	if err := c.Calcular(time.Now()); err != nil {
		t.Fatal(err)
	}
	// 2360 * 12% = 283.20 -> 283 (soles enteros); pendiente 2077
	if !c.Detraccion.Monto.Equal(dec("283")) || !c.Totales.Pendiente.Equal(dec("2077")) {
		t.Errorf("detracción %s, pendiente %s", c.Detraccion.Monto, c.Totales.Pendiente)
	}
	if c.TipoOperacion != "1001" {
		t.Errorf("tipo de operación %s, se esperaba 1001", c.TipoOperacion)
	}
	if len(c.Leyendas) != 2 || c.Leyendas[1].Codigo != LeyendaDetraccion {
		t.Errorf("leyendas %v", c.Leyendas)
	}

	// Cuotas que no suman el pendiente deben fallar.
	c.FormaPago.Cuotas[1].Monto = dec("1000")
	if err := c.Calcular(time.Now()); err == nil {
		t.Error("se esperaba error por suma de cuotas")
	}
}

func TestGratuitaYDescuento(t *testing.T) {
	c := facturaBase()
	c.Items = []Item{
		{Descripcion: "A", Cantidad: dec("10"), ValorUnitario: dec("10"), Descuento: dec("10"), AfectacionIGV: "10"},
		{Descripcion: "B", Cantidad: dec("2"), ValorUnitario: dec("5"), AfectacionIGV: "15"},
		{Descripcion: "C", Cantidad: dec("1"), ValorUnitario: dec("8"), AfectacionIGV: "31"},
	}
	if err := c.Calcular(time.Now()); err != nil {
		t.Fatal(err)
	}
	tot := c.Totales
	// A: 100 - 10 = 90, IGV 16.20. B y C gratuitas: 10 + 8 = 18, IGV referencial 1.80.
	esperado := map[string][2]decimal.Decimal{
		"gravadas":      {tot.Gravadas, dec("90")},
		"igv":           {tot.IGV, dec("16.2")},
		"total":         {tot.Total, dec("106.2")},
		"gratuitas":     {tot.Gratuitas, dec("18")},
		"igv gratuitas": {tot.IGVGratuitas, dec("1.8")},
		"descuentos":    {tot.Descuentos, dec("10")},
		"factor":        {c.Items[0].FactorDescuento, dec("0.1")},
		"precio A":      {c.Items[0].PrecioUnitario, dec("10.62")},
	}
	for n, v := range esperado {
		if !v[0].Equal(v[1]) {
			t.Errorf("%s = %s, se esperaba %s", n, v[0], v[1])
		}
	}
}

func TestNotaCredito(t *testing.T) {
	c := facturaBase()
	c.Tipo, c.Serie = TipoNotaCredito, "FC01"
	c.Items = []Item{{Descripcion: "X", Cantidad: dec("1"), ValorUnitario: dec("10"), AfectacionIGV: "10"}}
	c.Nota = &Nota{Codigo: "07", Motivo: "DEVOLUCION", DocAfectadoTipo: "01", DocAfectado: "F001-1"}
	if err := c.Calcular(time.Now()); err != nil {
		t.Fatal(err)
	}
	// Serie B para una nota que modifica una factura: error.
	c.Serie = "BC01"
	if err := c.Calcular(time.Now()); err == nil {
		t.Error("se esperaba error por serie B en nota de factura")
	}
	c.Serie = "FC01"
	c.Nota.Codigo = "99"
	if err := c.Calcular(time.Now()); err == nil {
		t.Error("se esperaba error por motivo inválido")
	}
}
