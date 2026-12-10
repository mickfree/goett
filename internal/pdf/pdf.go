// Package pdf genera la representación impresa (PDF A4 con código QR) de un
// comprobante electrónico.
package pdf

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/go-pdf/fpdf"
	"github.com/shopspring/decimal"
	"github.com/skip2/go-qrcode"

	"goett/internal/dominio"
)

type Opciones struct {
	// Beta agrega una marca de agua indicando que el comprobante no tiene valor.
	Beta bool
}

var titulos = map[string]string{
	dominio.TipoFactura:     "FACTURA ELECTRÓNICA",
	dominio.TipoBoleta:      "BOLETA DE VENTA ELECTRÓNICA",
	dominio.TipoNotaCredito: "NOTA DE CRÉDITO ELECTRÓNICA",
	dominio.TipoNotaDebito:  "NOTA DE DÉBITO ELECTRÓNICA",
}

var tiposDocIdentidad = map[string]string{
	"0": "DOC.", "1": "DNI", "4": "C.E.", "6": "RUC", "7": "PASAPORTE", "A": "CED. DIPL.",
}

var unidades = map[string]string{
	"NIU": "UNIDAD", "ZZ": "SERVICIO", "KGM": "KG", "MTR": "METRO", "LTR": "LITRO",
	"BX": "CAJA", "PK": "PAQUETE", "GLL": "GALÓN", "TNE": "TONELADA", "HUR": "HORA", "DAY": "DÍA",
}

var operaciones = map[string]string{
	"0101": "Venta interna", "0200": "Exportación de bienes", "0201": "Exportación de servicios",
	"1001": "Operación sujeta a detracción", "1004": "Operación sujeta a detracción - transporte de carga",
}

// ContenidoQR arma el texto del código QR según el formato de SUNAT:
// RUC|TIPO|SERIE|NUMERO|IGV|TOTAL|FECHA|TIPO DOC CLIENTE|NUM DOC CLIENTE|HASH|
func ContenidoQR(c *dominio.Comprobante, hash string) string {
	return strings.Join([]string{
		c.Emisor.RUC, c.Tipo, c.Serie, fmt.Sprint(c.Numero),
		c.Totales.IGV.StringFixed(2), c.Totales.Total.StringFixed(2), c.FechaEmision,
		c.Cliente.TipoDoc, c.Cliente.NumDoc, hash,
	}, "|") + "|"
}

const (
	margen  = 12.0
	anchoUt = 186.0 // ancho útil A4 (210 - 2*12)
)

type generador struct {
	p  *fpdf.Fpdf
	tr func(string) string
	c  *dominio.Comprobante
}

// Generar devuelve el PDF de un comprobante ya calculado (Calcular) y firmado (hash).
func Generar(c *dominio.Comprobante, hash string, op Opciones) ([]byte, error) {
	p := fpdf.New("P", "mm", "A4", "")
	p.SetMargins(margen, margen, margen)
	p.SetAutoPageBreak(false, 0)
	p.SetTitle(titulos[c.Tipo]+" "+c.IDDocumento(), true)
	p.SetAuthor(c.Emisor.RazonSocial, true)
	p.SetCreator("goett", false)
	g := &generador{p: p, tr: p.UnicodeTranslatorFromDescriptor(""), c: c}

	if op.Beta {
		p.SetHeaderFunc(g.marcaAgua)
	}
	p.SetFooterFunc(g.piePagina)
	p.AliasNbPages("")
	p.AddPage()

	g.cabecera()
	g.datos()
	g.items()
	g.totales()
	g.adicionales()
	if err := g.qr(hash); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := p.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ---------- secciones ----------

func (g *generador) marcaAgua() {
	p := g.p
	p.SetFont("Helvetica", "B", 40)
	p.SetTextColor(232, 232, 232)
	p.TransformBegin()
	p.TransformRotate(35, 105, 150)
	p.Text(28, 160, g.tr("SIN VALOR TRIBUTARIO"))
	p.SetFont("Helvetica", "B", 20)
	p.Text(48, 175, g.tr("Ambiente de pruebas SUNAT (Beta)"))
	p.TransformEnd()
	p.SetTextColor(0, 0, 0)
}

func (g *generador) piePagina() {
	p := g.p
	p.SetY(-10)
	p.SetFont("Helvetica", "", 7)
	p.SetTextColor(120, 120, 120)
	p.CellFormat(anchoUt/2, 4, g.tr(titulos[g.c.Tipo]+" "+g.c.IDDocumento()), "", 0, "L", false, 0, "")
	p.CellFormat(anchoUt/2, 4, g.tr(fmt.Sprintf("Página %d de {nb}", p.PageNo())), "", 0, "R", false, 0, "")
	p.SetTextColor(0, 0, 0)
}

func (g *generador) cabecera() {
	p, c, tr := g.p, g.c, g.tr
	e := c.Emisor

	// Emisor (izquierda)
	p.SetXY(margen, margen)
	p.SetFont("Helvetica", "B", 13)
	p.MultiCell(118, 6, tr(e.RazonSocial), "", "L", false)
	p.SetFont("Helvetica", "", 8.5)
	if e.NombreComercial != "" {
		p.SetX(margen)
		p.MultiCell(118, 4.2, tr(e.NombreComercial), "", "L", false)
	}
	if dir := direccion(e.Direccion); dir != "" {
		p.SetX(margen)
		p.MultiCell(118, 4.2, tr(dir), "", "L", false)
	}
	yIzq := p.GetY()

	// Recuadro del documento (derecha)
	x, w, h := 136.0, 62.0, 30.0
	p.SetLineWidth(0.5)
	p.Rect(x, margen, w, h, "D")
	p.SetLineWidth(0.2)
	p.SetXY(x, margen+3)
	p.SetFont("Helvetica", "B", 11)
	p.CellFormat(w, 6, tr("R.U.C. N° "+e.RUC), "", 2, "C", false, 0, "")
	p.SetFillColor(30, 64, 120)
	p.SetTextColor(255, 255, 255)
	p.SetFont("Helvetica", "B", 9.5)
	p.CellFormat(w, 9, tr(titulos[c.Tipo]), "", 2, "C", true, 0, "")
	p.SetTextColor(0, 0, 0)
	p.SetFont("Helvetica", "B", 12)
	p.CellFormat(w, 8, c.IDDocumento(), "", 2, "C", false, 0, "")

	p.SetY(max(yIzq, margen+h) + 5)
}

func (g *generador) datos() {
	p, c, tr := g.p, g.c, g.tr
	type fila struct{ etiqueta, valor string }
	filas := []fila{
		{"Fecha de emisión", fecha(c.FechaEmision) + "  " + c.HoraEmision},
		{"Cliente", c.Cliente.RazonSocial},
		{tiposDocIdentidad[c.Cliente.TipoDoc], c.Cliente.NumDoc},
		{"Moneda", monedaNombre(c.Moneda)},
	}
	if c.Tipo == dominio.TipoFactura {
		fp := "Contado"
		if c.FormaPago.EsCredito() {
			fp = "Crédito"
		}
		filas = append(filas, fila{"Forma de pago", fp})
	}
	if op, ok := operaciones[c.TipoOperacion]; ok && c.TipoOperacion != "0101" {
		filas = append(filas, fila{"Tipo de operación", op})
	}
	if c.EsNota() && c.Nota != nil {
		filas = append(filas,
			fila{"Documento que modifica", tituloCorto(c.Nota.DocAfectadoTipo) + " " + c.Nota.DocAfectado},
			fila{"Motivo", c.Nota.Codigo + " - " + motivoNota(c) + ": " + c.Nota.Motivo})
	}

	y0 := p.GetY()
	p.SetY(y0 + 2)
	for _, f := range filas {
		p.SetX(margen + 2)
		p.SetFont("Helvetica", "B", 8.5)
		p.CellFormat(40, 5, tr(f.etiqueta+":"), "", 0, "L", false, 0, "")
		p.SetFont("Helvetica", "", 8.5)
		p.MultiCell(anchoUt-44, 5, tr(f.valor), "", "L", false)
	}
	p.Rect(margen, y0, anchoUt, p.GetY()-y0+2, "D")
	p.SetY(p.GetY() + 6)
}

type columna struct {
	titulo string
	ancho  float64
	alin   string
}

var columnas = []columna{
	{"Cant.", 15, "R"}, {"Unidad", 19, "C"}, {"Código", 19, "L"}, {"Descripción", 75, "L"},
	{"V. unitario", 21, "R"}, {"Dscto.", 15, "R"}, {"Importe", 22, "R"},
}

func (g *generador) encabezadoTabla() {
	p := g.p
	p.SetFont("Helvetica", "B", 8)
	p.SetFillColor(30, 64, 120)
	p.SetTextColor(255, 255, 255)
	p.SetX(margen)
	for _, col := range columnas {
		al := col.alin
		if al == "" {
			al = "L"
		}
		p.CellFormat(col.ancho, 6.5, g.tr(col.titulo), "", 0, al, true, 0, "")
	}
	p.Ln(6.5)
	p.SetTextColor(0, 0, 0)
}

func (g *generador) items() {
	p, c, tr := g.p, g.c, g.tr
	g.encabezadoTabla()
	p.SetFont("Helvetica", "", 8)
	const lh = 4.2
	for i, it := range c.Items {
		desc := it.Descripcion
		if it.Gratuito {
			desc += " [TRANSFERENCIA GRATUITA]"
		}
		lineas := p.SplitText(desc, columnas[3].ancho-2)
		h := float64(len(lineas))*lh + 2
		if p.GetY()+h > 297-60 { // deja espacio para totales y QR en la última página
			p.AddPage()
			g.encabezadoTabla()
			p.SetFont("Helvetica", "", 8)
		}
		y := p.GetY()
		if i%2 == 1 {
			p.SetFillColor(240, 243, 248)
			p.Rect(margen, y, anchoUt, h, "F")
		}
		importe := it.ValorVenta
		if it.Gratuito {
			importe = decimal.Zero // no se cobra; el valor referencial va en "V. unitario"
		}
		celdas := []string{
			it.Cantidad.String(), unidadNombre(it.Unidad), it.Codigo, "",
			miles(it.ValorUnitario, 2), descuento(it.Descuento), miles(importe, 2),
		}
		x := margen
		for j, col := range columnas {
			p.SetXY(x, y+1)
			if j == 3 {
				for k, l := range lineas {
					p.SetXY(x+1, y+1+float64(k)*lh)
					p.CellFormat(col.ancho-2, lh, tr(l), "", 0, "L", false, 0, "")
				}
			} else {
				p.CellFormat(col.ancho, lh, tr(celdas[j]), "", 0, col.alin, false, 0, "")
			}
			x += col.ancho
		}
		p.SetY(y + h)
	}
	p.SetDrawColor(30, 64, 120)
	p.Line(margen, p.GetY(), margen+anchoUt, p.GetY())
	p.SetDrawColor(0, 0, 0)
	p.Ln(3)
}

func (g *generador) totales() {
	p, c, tr := g.p, g.c, g.tr
	t := c.Totales
	simbolo := map[string]string{"PEN": "S/", "USD": "US$"}[c.Moneda]
	type fila struct {
		etiqueta string
		valor    decimal.Decimal
		siempre  bool
	}
	filas := []fila{
		{"Op. gravadas", t.Gravadas, true},
		{"Op. exoneradas", t.Exoneradas, false},
		{"Op. inafectas", t.Inafectas, false},
		{"Op. exportación", t.Exportacion, false},
		{"Op. gratuitas", t.Gratuitas, false},
		{"Descuentos", t.Descuentos, false},
		{"IGV 18%", t.IGV, true},
	}

	yIni := p.GetY()
	// Monto en letras y leyendas a la izquierda
	p.SetXY(margen, yIni)
	p.SetFont("Helvetica", "B", 8.5)
	p.MultiCell(110, 4.5, tr(dominio.MontoEnLetras(t.Total, c.Moneda)), "", "L", false)
	p.SetFont("Helvetica", "", 7.5)
	for _, l := range c.Leyendas {
		if l.Codigo == dominio.LeyendaMontoEnLetras {
			continue
		}
		p.SetX(margen)
		p.MultiCell(110, 4, tr(strings.ToUpper(l.Texto)), "", "L", false)
	}
	yIzq := p.GetY()

	// Totales a la derecha
	x := 128.0
	p.SetXY(x, yIni)
	for _, f := range filas {
		if !f.siempre && f.valor.IsZero() {
			continue
		}
		p.SetX(x)
		p.SetFont("Helvetica", "", 8.5)
		p.CellFormat(42, 5, tr(f.etiqueta), "", 0, "L", false, 0, "")
		p.CellFormat(28, 5, simbolo+" "+miles(f.valor, 2), "", 1, "R", false, 0, "")
	}
	p.SetX(x)
	p.SetFont("Helvetica", "B", 10)
	p.SetFillColor(30, 64, 120)
	p.SetTextColor(255, 255, 255)
	p.CellFormat(42, 7, tr("IMPORTE TOTAL"), "", 0, "L", true, 0, "")
	p.CellFormat(28, 7, simbolo+" "+miles(t.Total, 2), "", 1, "R", true, 0, "")
	p.SetTextColor(0, 0, 0)

	p.SetY(max(yIzq, p.GetY()) + 5)
}

func (g *generador) adicionales() {
	p, c, tr := g.p, g.c, g.tr
	if d := c.Detraccion; d != nil {
		p.SetX(margen)
		p.SetFont("Helvetica", "B", 8.5)
		p.CellFormat(anchoUt, 5, tr("Operación sujeta al Sistema de Pago de Obligaciones Tributarias (SPOT)"), "", 1, "L", false, 0, "")
		p.SetFont("Helvetica", "", 8.5)
		p.SetX(margen)
		p.MultiCell(anchoUt, 4.5, tr(fmt.Sprintf(
			"Bien o servicio: %s   Porcentaje: %s%%   Monto de detracción: S/ %s   Cta. Banco de la Nación: %s",
			d.Codigo, d.Porcentaje, miles(d.Monto, 2), d.Cuenta)), "", "L", false)
		p.Ln(3)
	}
	if c.FormaPago.EsCredito() && len(c.FormaPago.Cuotas) > 0 {
		p.SetX(margen)
		p.SetFont("Helvetica", "B", 8.5)
		p.CellFormat(anchoUt, 5, tr(fmt.Sprintf("Crédito - monto neto pendiente de pago: %s %s",
			monedaSimbolo(c.Moneda), miles(c.Totales.Pendiente, 2))), "", 1, "L", false, 0, "")
		p.SetFont("Helvetica", "B", 8)
		p.SetFillColor(230, 235, 243)
		p.SetX(margen)
		p.CellFormat(15, 5, tr("Cuota"), "1", 0, "C", true, 0, "")
		p.CellFormat(35, 5, tr("Vencimiento"), "1", 0, "C", true, 0, "")
		p.CellFormat(30, 5, tr("Monto"), "1", 1, "C", true, 0, "")
		p.SetFont("Helvetica", "", 8)
		for i, q := range c.FormaPago.Cuotas {
			p.SetX(margen)
			p.CellFormat(15, 5, fmt.Sprintf("%03d", i+1), "1", 0, "C", false, 0, "")
			p.CellFormat(35, 5, fecha(q.FechaPago), "1", 0, "C", false, 0, "")
			p.CellFormat(30, 5, miles(q.Monto, 2), "1", 1, "R", false, 0, "")
		}
		p.Ln(3)
	}
}

func (g *generador) qr(hash string) error {
	p, c, tr := g.p, g.c, g.tr
	png, err := qrcode.Encode(ContenidoQR(c, hash), qrcode.Medium, 512)
	if err != nil {
		return err
	}
	const tam = 30.0
	if p.GetY()+tam+4 > 297-14 {
		p.AddPage()
	}
	y := p.GetY() + 2
	p.RegisterImageOptionsReader("qr", fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(png))
	p.ImageOptions("qr", margen, y, tam, tam, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")

	p.SetXY(margen+tam+5, y+4)
	p.SetFont("Helvetica", "", 8)
	p.MultiCell(anchoUt-tam-5, 4.5, tr(fmt.Sprintf(
		"Representación impresa de la %s.\nConsulte su validez en www.sunat.gob.pe", strings.ToLower(titulos[c.Tipo]))), "", "L", false)
	p.SetX(margen + tam + 5)
	p.SetFont("Helvetica", "B", 8)
	p.CellFormat(25, 5, tr("Valor resumen:"), "", 0, "L", false, 0, "")
	p.SetFont("Courier", "", 8)
	p.CellFormat(0, 5, hash, "", 1, "L", false, 0, "")
	return nil
}

// ---------- utilidades ----------

func direccion(d dominio.Direccion) string {
	var partes []string
	for _, s := range []string{d.Direccion, d.Urbanizacion, d.Distrito, d.Provincia, d.Departamento} {
		if s = strings.TrimSpace(s); s != "" && s != "-" {
			partes = append(partes, s)
		}
	}
	return strings.Join(partes, " - ")
}

func fecha(iso string) string {
	if len(iso) != 10 {
		return iso
	}
	return iso[8:10] + "/" + iso[5:7] + "/" + iso[0:4]
}

func monedaNombre(m string) string {
	switch m {
	case "PEN":
		return "SOLES (PEN)"
	case "USD":
		return "DÓLARES AMERICANOS (USD)"
	}
	return m
}

func monedaSimbolo(m string) string {
	if m == "USD" {
		return "US$"
	}
	return "S/"
}

func unidadNombre(u string) string {
	if n, ok := unidades[u]; ok {
		return n
	}
	return u
}

func tituloCorto(tipo string) string {
	switch tipo {
	case dominio.TipoFactura:
		return "FACTURA"
	case dominio.TipoBoleta:
		return "BOLETA"
	}
	return tipo
}

func motivoNota(c *dominio.Comprobante) string {
	if c.Tipo == dominio.TipoNotaDebito {
		return dominio.MotivosNotaDebito[c.Nota.Codigo]
	}
	return dominio.MotivosNotaCredito[c.Nota.Codigo]
}

func descuento(d decimal.Decimal) string {
	if d.IsZero() {
		return ""
	}
	return miles(d, 2)
}

// miles formatea con separador de miles: 1270.27 -> 1,270.27.
func miles(d decimal.Decimal, dec int32) string {
	s := d.StringFixed(dec)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	entero, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, r := range entero {
		if i > 0 && (len(entero)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	out := b.String()
	if frac != "" {
		out += "." + frac
	}
	if neg {
		out = "-" + out
	}
	return out
}
