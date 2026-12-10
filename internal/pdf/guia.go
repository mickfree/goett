package pdf

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/go-pdf/fpdf"
	"github.com/skip2/go-qrcode"

	"goett/internal/dominio"
)

var titulosGuia = map[string]string{
	dominio.TipoGuiaRemitente:     "GUÍA DE REMISIÓN ELECTRÓNICA REMITENTE",
	dominio.TipoGuiaTransportista: "GUÍA DE REMISIÓN ELECTRÓNICA TRANSPORTISTA",
}

var modalidades = map[string]string{
	dominio.ModalidadPublico: "Transporte público",
	dominio.ModalidadPrivado: "Transporte privado",
}

type generadorGuia struct {
	p  *fpdf.Fpdf
	tr func(string) string
	g  *dominio.Guia
}

// GenerarGuia devuelve el PDF de una guía de remisión ya preparada. enlaceQR es
// la URL que SUNAT devuelve en el CDR; si está vacía (aún sin CDR) no se imprime QR.
func GenerarGuia(g *dominio.Guia, hash, enlaceQR string, op Opciones) ([]byte, error) {
	p := fpdf.New("P", "mm", "A4", "")
	p.SetMargins(margen, margen, margen)
	p.SetAutoPageBreak(false, 0)
	p.SetTitle(titulosGuia[g.Tipo]+" "+g.IDDocumento(), true)
	p.SetAuthor(g.Emisor.RazonSocial, true)
	p.SetCreator("goett", false)
	tr := p.UnicodeTranslatorFromDescriptor("")
	gg := &generadorGuia{p: p, tr: tr, g: g}

	if op.Beta {
		base := &generador{p: p, tr: tr}
		p.SetHeaderFunc(func() {
			base.marcaAgua()
			p.SetFont("Helvetica", "B", 13)
			p.SetTextColor(232, 232, 232)
			p.TransformBegin()
			p.TransformRotate(35, 105, 150)
			p.Text(52, 188, tr("Servidor de pruebas GRE"))
			p.TransformEnd()
			p.SetTextColor(0, 0, 0)
		})
	}
	p.SetFooterFunc(gg.piePagina)
	p.AliasNbPages("")
	p.AddPage()

	gg.cabecera()
	gg.datos()
	gg.items()
	gg.observaciones()
	if err := gg.qr(hash, enlaceQR); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	if err := p.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (gg *generadorGuia) piePagina() {
	p := gg.p
	p.SetY(-10)
	p.SetFont("Helvetica", "", 7)
	p.SetTextColor(120, 120, 120)
	p.CellFormat(anchoUt/2, 4, gg.tr(titulosGuia[gg.g.Tipo]+" "+gg.g.IDDocumento()), "", 0, "L", false, 0, "")
	p.CellFormat(anchoUt/2, 4, gg.tr(fmt.Sprintf("Página %d de {nb}", p.PageNo())), "", 0, "R", false, 0, "")
	p.SetTextColor(0, 0, 0)
}

func (gg *generadorGuia) cabecera() {
	p, g, tr := gg.p, gg.g, gg.tr
	e := g.Emisor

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
	if g.RegistroMTC != "" {
		p.SetX(margen)
		p.MultiCell(118, 4.2, tr("Registro MTC: "+g.RegistroMTC), "", "L", false)
	}
	yIzq := p.GetY()

	x, w, h := 136.0, 62.0, 31.0
	p.SetLineWidth(0.5)
	p.Rect(x, margen, w, h, "D")
	p.SetLineWidth(0.2)
	p.SetXY(x, margen+3)
	p.SetFont("Helvetica", "B", 11)
	p.CellFormat(w, 6, tr("R.U.C. N° "+e.RUC), "", 2, "C", false, 0, "")
	p.SetFillColor(30, 64, 120)
	p.SetTextColor(255, 255, 255)
	p.SetFont("Helvetica", "B", 8.5)
	p.MultiCell(w, 5, tr(titulosGuia[g.Tipo]), "", "C", true)
	p.SetTextColor(0, 0, 0)
	p.SetX(x)
	p.SetFont("Helvetica", "B", 12)
	p.CellFormat(w, 8, g.IDDocumento(), "", 2, "C", false, 0, "")

	p.SetY(max(yIzq, margen+h) + 5)
}

type fila struct{ etiqueta, valor string }

func (gg *generadorGuia) seccion(titulo string, filas []fila) {
	p, tr := gg.p, gg.tr
	if len(filas) == 0 {
		return
	}
	if p.GetY()+float64(len(filas))*5+12 > 297-20 {
		p.AddPage()
	}
	p.SetX(margen)
	p.SetFont("Helvetica", "B", 8)
	p.SetFillColor(230, 235, 243)
	p.CellFormat(anchoUt, 5.5, tr(titulo), "", 1, "L", true, 0, "")
	y0 := p.GetY()
	p.SetY(y0 + 1)
	for _, f := range filas {
		p.SetX(margen + 2)
		p.SetFont("Helvetica", "B", 8)
		p.CellFormat(46, 4.6, tr(f.etiqueta+":"), "", 0, "L", false, 0, "")
		p.SetFont("Helvetica", "", 8)
		p.MultiCell(anchoUt-50, 4.6, tr(f.valor), "", "L", false)
	}
	p.Rect(margen, y0, anchoUt, p.GetY()-y0+1, "D")
	p.SetY(p.GetY() + 4)
}

func persona(p dominio.Persona) string {
	return fmt.Sprintf("%s  -  %s %s", p.RazonSocial, docIdentidad(p.TipoDoc), p.NumDoc)
}

func docIdentidad(tipo string) string {
	if n, ok := tiposDocIdentidad[tipo]; ok {
		return n
	}
	return "DOC."
}

func punto(pt dominio.Punto) string {
	s := pt.Direccion + "  (ubigeo " + pt.Ubigeo + ")"
	if pt.RUC != "" {
		s += "  - establecimiento " + pt.CodLocal + " de RUC " + pt.RUC
	}
	return s
}

func (gg *generadorGuia) datos() {
	g, t := gg.g, gg.g.Traslado

	general := []fila{{"Fecha de emisión", fecha(g.FechaEmision) + "  " + g.HoraEmision}}
	if g.Remitente != nil {
		general = append(general, fila{"Remitente", persona(*g.Remitente)})
	}
	general = append(general, fila{"Destinatario", persona(g.Destinatario)})
	for _, d := range g.Documentos {
		general = append(general, fila{"Doc. relacionado", fmt.Sprintf("%s %s (RUC %s)",
			dominio.DocumentosRelacionados[d.Tipo], d.Numero, d.EmisorRUC)})
	}
	gg.seccion("DATOS GENERALES", general)

	traslado := []fila{}
	if g.Tipo == dominio.TipoGuiaRemitente {
		traslado = append(traslado,
			fila{"Motivo de traslado", t.Motivo + " - " + t.DescripcionMotivo},
			fila{"Modalidad de transporte", modalidades[t.Modalidad]})
	}
	etiquetaFecha := "Fecha de inicio de traslado"
	if t.Modalidad == dominio.ModalidadPublico {
		etiquetaFecha = "Entrega al transportista"
	}
	peso := t.PesoBruto.String() + " " + map[string]string{"KGM": "KG", "TNE": "TONELADAS"}[t.UnidadPeso]
	traslado = append(traslado, fila{etiquetaFecha, fecha(t.FechaInicio)}, fila{"Peso bruto total", peso})
	if t.Bultos > 0 {
		traslado = append(traslado, fila{"Número de bultos", fmt.Sprint(t.Bultos)})
	}
	if len(t.Indicadores) > 0 {
		var ind []string
		for _, i := range t.Indicadores {
			ind = append(ind, strings.TrimPrefix(dominio.IndicadoresGuia[i], "SUNAT_Envio_Indicador"))
		}
		traslado = append(traslado, fila{"Indicadores", strings.Join(ind, ", ")})
	}
	traslado = append(traslado, fila{"Punto de partida", punto(g.Partida)}, fila{"Punto de llegada", punto(g.Llegada)})
	gg.seccion("DATOS DEL TRASLADO", traslado)

	transporte := []fila{}
	if tr := g.Transportista; tr != nil {
		s := tr.RazonSocial + "  -  RUC " + tr.RUC
		if tr.RegistroMTC != "" {
			s += "  -  MTC " + tr.RegistroMTC
		}
		transporte = append(transporte, fila{"Transportista", s})
	}
	for i, v := range g.Vehiculos {
		et := "Vehículo principal"
		if i > 0 {
			et = "Vehículo secundario"
		}
		s := "Placa " + v.Placa
		if v.TUC != "" {
			s += "  -  TUC/CHV " + v.TUC
		}
		transporte = append(transporte, fila{et, s})
	}
	for i, c := range g.Conductores {
		et := "Conductor principal"
		if i > 0 {
			et = "Conductor secundario"
		}
		transporte = append(transporte, fila{et, fmt.Sprintf("%s %s  -  %s %s  -  Licencia %s",
			c.Nombres, c.Apellidos, docIdentidad(c.TipoDoc), c.NumDoc, c.Licencia)})
	}
	gg.seccion("DATOS DEL TRANSPORTE", transporte)
}

var columnasGuia = []columna{
	{"N°", 10, "C"}, {"Código", 26, "L"}, {"Descripción", 110, "L"}, {"Unidad", 20, "C"}, {"Cantidad", 20, "R"},
}

func (gg *generadorGuia) encabezadoTabla() {
	p := gg.p
	p.SetFont("Helvetica", "B", 8)
	p.SetFillColor(30, 64, 120)
	p.SetTextColor(255, 255, 255)
	p.SetX(margen)
	for _, col := range columnasGuia {
		p.CellFormat(col.ancho, 6.5, gg.tr(col.titulo), "", 0, col.alin, true, 0, "")
	}
	p.Ln(6.5)
	p.SetTextColor(0, 0, 0)
}

func (gg *generadorGuia) items() {
	p, tr := gg.p, gg.tr
	gg.encabezadoTabla()
	p.SetFont("Helvetica", "", 8)
	const lh = 4.2
	for i, it := range gg.g.Items {
		lineas := p.SplitText(it.Descripcion, columnasGuia[2].ancho-2)
		h := float64(len(lineas))*lh + 2
		if p.GetY()+h > 297-50 {
			p.AddPage()
			gg.encabezadoTabla()
			p.SetFont("Helvetica", "", 8)
		}
		y := p.GetY()
		if i%2 == 1 {
			p.SetFillColor(240, 243, 248)
			p.Rect(margen, y, anchoUt, h, "F")
		}
		celdas := []string{fmt.Sprint(i + 1), it.Codigo, "", unidadNombre(it.Unidad), it.Cantidad.String()}
		x := margen
		for j, col := range columnasGuia {
			if j == 2 {
				for k, l := range lineas {
					p.SetXY(x+1, y+1+float64(k)*lh)
					p.CellFormat(col.ancho-2, lh, tr(l), "", 0, "L", false, 0, "")
				}
			} else {
				p.SetXY(x, y+1)
				p.CellFormat(col.ancho, lh, tr(celdas[j]), "", 0, col.alin, false, 0, "")
			}
			x += col.ancho
		}
		p.SetY(y + h)
	}
	p.SetDrawColor(30, 64, 120)
	p.Line(margen, p.GetY(), margen+anchoUt, p.GetY())
	p.SetDrawColor(0, 0, 0)
	p.Ln(4)
}

func (gg *generadorGuia) observaciones() {
	p, g, tr := gg.p, gg.g, gg.tr
	if strings.TrimSpace(g.Observaciones) == "" {
		return
	}
	p.SetX(margen)
	p.SetFont("Helvetica", "B", 8.5)
	p.CellFormat(anchoUt, 5, tr("Observaciones"), "", 1, "L", false, 0, "")
	p.SetFont("Helvetica", "", 8.5)
	p.SetX(margen)
	p.MultiCell(anchoUt, 4.5, tr(g.Observaciones), "", "L", false)
	p.Ln(3)
}

func (gg *generadorGuia) qr(hash, enlace string) error {
	p, g, tr := gg.p, gg.g, gg.tr
	const tam = 30.0
	if p.GetY()+tam+4 > 297-14 {
		p.AddPage()
	}
	y := p.GetY() + 2
	x := margen
	if enlace != "" {
		png, err := qrcode.Encode(enlace, qrcode.Medium, 512)
		if err != nil {
			return err
		}
		p.RegisterImageOptionsReader("qr", fpdf.ImageOptions{ImageType: "PNG"}, bytes.NewReader(png))
		p.ImageOptions("qr", margen, y, tam, tam, false, fpdf.ImageOptions{ImageType: "PNG"}, 0, "")
		x = margen + tam + 5
	}
	p.SetXY(x, y+4)
	p.SetFont("Helvetica", "", 8)
	texto := fmt.Sprintf("Representación impresa de la %s.\nConsulte su validez en www.sunat.gob.pe", strings.ToLower(titulosGuia[g.Tipo]))
	if enlace == "" {
		texto += "\n(Código QR disponible cuando SUNAT emita la constancia de recepción.)"
	}
	p.MultiCell(anchoUt-(x-margen), 4.5, tr(texto), "", "L", false)
	p.SetX(x)
	p.SetFont("Helvetica", "B", 8)
	p.CellFormat(25, 5, tr("Valor resumen:"), "", 0, "L", false, 0, "")
	p.SetFont("Courier", "", 8)
	p.CellFormat(0, 5, hash, "", 1, "L", false, 0, "")
	return nil
}
