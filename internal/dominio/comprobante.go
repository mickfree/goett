// Package dominio contiene el modelo de los comprobantes electrónicos y las
// reglas de cálculo (IGV, totales, redondeo). No sabe nada de XML ni de SUNAT.
package dominio

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Tipos de comprobante (catálogo 01).
const (
	TipoFactura     = "01"
	TipoBoleta      = "03"
	TipoNotaCredito = "07"
	TipoNotaDebito  = "08"
)

// Grupos de afectación del IGV (catálogo 07 agrupado).
const (
	GrupoGravado     = "gravado"
	GrupoExonerado   = "exonerado"
	GrupoInafecto    = "inafecto"
	GrupoExportacion = "exportacion"
)

// Tipos de documento de identidad (catálogo 06).
const (
	DocSinDocumento = "0"
	DocDNI          = "1"
	DocRUC          = "6"
)

// Códigos de leyenda (catálogo 52).
const (
	LeyendaMontoEnLetras = "1000"
	LeyendaGratuita      = "1002"
	LeyendaDetraccion    = "2006"
)

// TasaIGV es la tasa general del IGV (incluye IPM).
var TasaIGV = decimal.RequireFromString("0.18")

// ClasificarAfectacion devuelve el grupo y si es una operación gratuita
// (no onerosa) para un código del catálogo 07.
func ClasificarAfectacion(cod string) (grupo string, gratuito bool, ok bool) {
	switch cod {
	case "10":
		return GrupoGravado, false, true
	case "11", "12", "13", "14", "15", "16":
		return GrupoGravado, true, true
	case "20":
		return GrupoExonerado, false, true
	case "21":
		return GrupoExonerado, true, true
	case "30":
		return GrupoInafecto, false, true
	case "31", "32", "33", "34", "35", "36", "37":
		return GrupoInafecto, true, true
	case "40":
		return GrupoExportacion, false, true
	}
	return "", false, false
}

// Motivos de nota de crédito (catálogo 09) y de débito (catálogo 10).
var (
	MotivosNotaCredito = map[string]string{
		"01": "Anulación de la operación", "02": "Anulación por error en el RUC",
		"03": "Corrección por error en la descripción", "04": "Descuento global",
		"05": "Descuento por ítem", "06": "Devolución total", "07": "Devolución por ítem",
		"08": "Bonificación", "09": "Disminución en el valor", "10": "Otros conceptos",
		"11": "Ajustes de operaciones de exportación", "12": "Ajustes afectos al IVAP",
		"13": "Corrección del monto neto pendiente de pago y/o fechas de vencimiento",
	}
	MotivosNotaDebito = map[string]string{
		"01": "Intereses por mora", "02": "Aumento en el valor", "03": "Penalidades / otros conceptos",
		"11": "Ajustes de operaciones de exportación", "12": "Ajustes afectos al IVAP",
	}
)

type Direccion struct {
	Ubigeo       string `json:"ubigeo"`
	Departamento string `json:"departamento"`
	Provincia    string `json:"provincia"`
	Distrito     string `json:"distrito"`
	Urbanizacion string `json:"urbanizacion"`
	Direccion    string `json:"direccion"`
	// CodLocal es el código de establecimiento anexo registrado en SUNAT ("0000" = domicilio fiscal).
	CodLocal string `json:"cod_local"`
}

type Emisor struct {
	RUC             string    `json:"ruc"`
	RazonSocial     string    `json:"razon_social"`
	NombreComercial string    `json:"nombre_comercial"`
	Direccion       Direccion `json:"direccion"`
}

type Cliente struct {
	TipoDoc     string `json:"tipo_doc"`
	NumDoc      string `json:"num_doc"`
	RazonSocial string `json:"razon_social"`
}

type Item struct {
	Codigo      string          `json:"codigo"`
	Descripcion string          `json:"descripcion"`
	Unidad      string          `json:"unidad"` // catálogo 03 (NIU = unidad, ZZ = servicio)
	Cantidad    decimal.Decimal `json:"cantidad"`
	// ValorUnitario es sin IGV. En operaciones gratuitas es el valor referencial.
	ValorUnitario decimal.Decimal `json:"valor_unitario"`
	// Descuento del ítem, sin IGV (monto total, no unitario).
	Descuento     decimal.Decimal `json:"descuento"`
	AfectacionIGV string          `json:"afectacion_igv"`

	// Calculados por Calcular().
	Grupo           string          `json:"-"`
	Gratuito        bool            `json:"-"`
	ValorBruto      decimal.Decimal `json:"-"` // cantidad * valor unitario
	FactorDescuento decimal.Decimal `json:"-"`
	ValorVenta      decimal.Decimal `json:"-"` // bruto - descuento
	IGV             decimal.Decimal `json:"-"`
	PorcentajeIGV   decimal.Decimal `json:"-"`
	PrecioUnitario  decimal.Decimal `json:"-"` // con IGV; en gratuitas, valor referencial
}

type Cuota struct {
	Monto     decimal.Decimal `json:"monto"`
	FechaPago string          `json:"fecha_pago"`
}

type FormaPago struct {
	Tipo   string  `json:"tipo"` // "contado" (por defecto) o "credito"
	Cuotas []Cuota `json:"cuotas"`
}

// EsCredito indica si la forma de pago es al crédito.
func (f FormaPago) EsCredito() bool { return strings.EqualFold(f.Tipo, "credito") }

type Detraccion struct {
	Codigo     string          `json:"codigo"`     // bien o servicio, catálogo 54 (p. ej. 037)
	Porcentaje decimal.Decimal `json:"porcentaje"` // p. ej. 12
	Cuenta     string          `json:"cuenta"`     // cuenta de detracciones en el Banco de la Nación
	MedioPago  string          `json:"medio_pago"` // catálogo 59; por defecto 001 (depósito en cuenta)

	Monto decimal.Decimal `json:"-"` // calculado, en soles
}

type Nota struct {
	Codigo          string `json:"codigo"` // catálogo 09 (crédito) o 10 (débito)
	Motivo          string `json:"motivo"`
	DocAfectadoTipo string `json:"doc_afectado_tipo"` // 01 o 03
	DocAfectado     string `json:"doc_afectado"`      // SERIE-NUMERO, p. ej. F001-1
}

type Leyenda struct {
	Codigo string
	Texto  string
}

type Totales struct {
	Gravadas     decimal.Decimal
	Exoneradas   decimal.Decimal
	Inafectas    decimal.Decimal
	Exportacion  decimal.Decimal
	Gratuitas    decimal.Decimal
	IGVGratuitas decimal.Decimal // IGV referencial de las gratuitas gravadas (no se cobra)
	Descuentos   decimal.Decimal
	IGV          decimal.Decimal
	ValorVenta   decimal.Decimal // suma de valores de venta onerosos (sin impuestos)
	Total        decimal.Decimal // importe total
	Pendiente    decimal.Decimal // monto neto pendiente de pago (total - detracción)
}

type Comprobante struct {
	Tipo          string      `json:"tipo"`
	Serie         string      `json:"serie"`
	Numero        int64       `json:"numero"`
	FechaEmision  string      `json:"fecha_emision"` // YYYY-MM-DD; vacío = hoy (hora de Lima)
	HoraEmision   string      `json:"hora_emision"`  // HH:MM:SS; vacío = ahora
	Moneda        string      `json:"moneda"`
	TipoOperacion string      `json:"tipo_operacion"` // catálogo 51; vacío = se deduce
	Emisor        Emisor      `json:"emisor"`
	Cliente       Cliente     `json:"cliente"`
	Items         []Item      `json:"items"`
	FormaPago     FormaPago   `json:"forma_pago"`
	Detraccion    *Detraccion `json:"detraccion"`
	Nota          *Nota       `json:"nota"` // solo notas de crédito y débito

	Totales  Totales   `json:"-"`
	Leyendas []Leyenda `json:"-"`
}

// EsNota indica si es nota de crédito o de débito.
func (c *Comprobante) EsNota() bool { return c.Tipo == TipoNotaCredito || c.Tipo == TipoNotaDebito }

// NombreArchivo devuelve RUC-TIPO-SERIE-NUMERO, el nombre que exige SUNAT.
func (c *Comprobante) NombreArchivo() string {
	return fmt.Sprintf("%s-%s-%s-%d", c.Emisor.RUC, c.Tipo, c.Serie, c.Numero)
}

// IDDocumento devuelve SERIE-NUMERO, p. ej. F001-1.
func (c *Comprobante) IDDocumento() string {
	return fmt.Sprintf("%s-%d", c.Serie, c.Numero)
}

var (
	reRUC         = regexp.MustCompile(`^(10|15|16|17|20)\d{9}$`)
	reSerie       = regexp.MustCompile(`^[FB][A-Z0-9]{3}$`)
	reFecha       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reHora        = regexp.MustCompile(`^\d{2}:\d{2}:\d{2}$`)
	reDocAfectado = regexp.MustCompile(`^([FB][A-Z0-9]{3})-(\d{1,8})$`)
	reCodigo54    = regexp.MustCompile(`^\d{3}$`)
	cien          = decimal.NewFromInt(100)
)

// Calcular valida el comprobante, completa valores por defecto y calcula
// los importes de cada ítem, los totales y las leyendas.
func (c *Comprobante) Calcular(ahora time.Time) error {
	c.completarDefaults(ahora)
	if err := c.validar(); err != nil {
		return err
	}

	var t Totales
	for i := range c.Items {
		it := &c.Items[i]
		it.Grupo, it.Gratuito, _ = ClasificarAfectacion(it.AfectacionIGV)
		it.ValorBruto = it.Cantidad.Mul(it.ValorUnitario)
		it.ValorVenta = it.ValorBruto.Sub(it.Descuento).Round(2)
		it.FactorDescuento = decimal.Zero
		if it.Descuento.IsPositive() {
			it.FactorDescuento = it.Descuento.Div(it.ValorBruto).Round(5)
		}

		it.PorcentajeIGV, it.IGV = decimal.Zero, decimal.Zero
		if it.Grupo == GrupoGravado {
			it.PorcentajeIGV = TasaIGV.Mul(cien)
			it.IGV = it.ValorVenta.Mul(TasaIGV).Round(2)
		}

		if it.Gratuito {
			it.PrecioUnitario = it.ValorUnitario // valor referencial unitario
			t.Gratuitas = t.Gratuitas.Add(it.ValorVenta)
			t.IGVGratuitas = t.IGVGratuitas.Add(it.IGV)
			continue
		}

		if it.Descuento.IsZero() {
			it.PrecioUnitario = it.ValorUnitario.Add(it.ValorUnitario.Mul(it.PorcentajeIGV).Div(cien)).Round(10)
		} else {
			it.PrecioUnitario = it.ValorVenta.Add(it.IGV).Div(it.Cantidad).Round(10)
		}
		switch it.Grupo {
		case GrupoGravado:
			t.Gravadas = t.Gravadas.Add(it.ValorVenta)
		case GrupoExonerado:
			t.Exoneradas = t.Exoneradas.Add(it.ValorVenta)
		case GrupoInafecto:
			t.Inafectas = t.Inafectas.Add(it.ValorVenta)
		case GrupoExportacion:
			t.Exportacion = t.Exportacion.Add(it.ValorVenta)
		}
		t.Descuentos = t.Descuentos.Add(it.Descuento.Round(2))
		t.IGV = t.IGV.Add(it.IGV)
		t.ValorVenta = t.ValorVenta.Add(it.ValorVenta)
	}
	t.Total = t.ValorVenta.Add(t.IGV)
	t.Pendiente = t.Total

	if d := c.Detraccion; d != nil {
		// El depósito de detracción se redondea a soles enteros.
		d.Monto = t.Total.Mul(d.Porcentaje).Div(cien).Round(0)
		t.Pendiente = t.Total.Sub(d.Monto)
	}
	c.Totales = t

	if err := c.validarFormaPago(); err != nil {
		return err
	}

	c.Leyendas = []Leyenda{{LeyendaMontoEnLetras, MontoEnLetras(t.Total, c.Moneda)}}
	if t.Gratuitas.IsPositive() {
		c.Leyendas = append(c.Leyendas, Leyenda{LeyendaGratuita, "TRANSFERENCIA GRATUITA DE UN BIEN Y/O SERVICIO PRESTADO GRATUITAMENTE"})
	}
	if c.Detraccion != nil {
		c.Leyendas = append(c.Leyendas, Leyenda{LeyendaDetraccion, "Operación sujeta a detracción"})
	}
	return nil
}

func (c *Comprobante) completarDefaults(ahora time.Time) {
	lima := time.FixedZone("America/Lima", -5*3600)
	ahora = ahora.In(lima)
	if c.FechaEmision == "" {
		c.FechaEmision = ahora.Format("2006-01-02")
	}
	if c.HoraEmision == "" {
		c.HoraEmision = ahora.Format("15:04:05")
	}
	if c.Moneda == "" {
		c.Moneda = "PEN"
	}
	if c.Emisor.Direccion.CodLocal == "" {
		c.Emisor.Direccion.CodLocal = "0000"
	}
	if c.FormaPago.Tipo == "" {
		c.FormaPago.Tipo = "contado"
	}
	if c.Detraccion != nil && c.Detraccion.MedioPago == "" {
		c.Detraccion.MedioPago = "001"
	}
	c.Serie = strings.ToUpper(c.Serie)

	exportacion := false
	for i := range c.Items {
		if c.Items[i].Unidad == "" {
			c.Items[i].Unidad = "NIU"
		}
		if c.Items[i].AfectacionIGV == "40" {
			exportacion = true
		}
	}
	if c.TipoOperacion == "" && !c.EsNota() {
		switch {
		case c.Detraccion != nil:
			c.TipoOperacion = "1001" // operación sujeta a detracción
		case exportacion:
			c.TipoOperacion = "0200" // exportación de bienes
		default:
			c.TipoOperacion = "0101" // venta interna
		}
	}
}

// EsExportacion indica si el tipo de operación es de exportación (02xx).
func (c *Comprobante) EsExportacion() bool { return strings.HasPrefix(c.TipoOperacion, "02") }

func (c *Comprobante) validar() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	// Tipo de documento "base": el propio, o el que modifica la nota.
	base := c.Tipo
	switch c.Tipo {
	case TipoFactura, TipoBoleta:
		if c.Nota != nil {
			add("solo las notas de crédito o débito llevan el bloque \"nota\"")
		}
	case TipoNotaCredito, TipoNotaDebito:
		base = c.validarNota(add)
	default:
		add("tipo de comprobante %q no soportado (01, 03, 07 u 08)", c.Tipo)
	}

	if !reSerie.MatchString(c.Serie) {
		add("serie %q inválida (F o B + 3 caracteres, p. ej. F001)", c.Serie)
	} else {
		if base == TipoFactura && c.Serie[0] != 'F' {
			add("serie %q inválida: las facturas y sus notas usan series que empiezan con F", c.Serie)
		}
		if base == TipoBoleta && c.Serie[0] != 'B' {
			add("serie %q inválida: las boletas y sus notas usan series que empiezan con B", c.Serie)
		}
	}
	if base == TipoFactura && c.Cliente.TipoDoc != DocRUC && !c.EsExportacion() {
		add("la factura requiere cliente con RUC (tipo_doc 6), salvo exportación")
	}

	if c.Numero < 1 || c.Numero > 99999999 {
		add("número %d fuera de rango (1 a 99999999)", c.Numero)
	}
	if !reFecha.MatchString(c.FechaEmision) {
		add("fecha_emision %q inválida (YYYY-MM-DD)", c.FechaEmision)
	}
	if !reHora.MatchString(c.HoraEmision) {
		add("hora_emision %q inválida (HH:MM:SS)", c.HoraEmision)
	}
	if c.Moneda != "PEN" && c.Moneda != "USD" {
		add("moneda %q no soportada (PEN o USD)", c.Moneda)
	}
	if !reRUC.MatchString(c.Emisor.RUC) {
		add("RUC del emisor %q inválido", c.Emisor.RUC)
	}
	if strings.TrimSpace(c.Emisor.RazonSocial) == "" {
		add("falta razón social del emisor")
	}
	if c.Cliente.TipoDoc == DocRUC && !reRUC.MatchString(c.Cliente.NumDoc) {
		add("RUC del cliente %q inválido", c.Cliente.NumDoc)
	}
	if c.Cliente.TipoDoc == DocDNI && len(c.Cliente.NumDoc) != 8 {
		add("DNI del cliente %q inválido", c.Cliente.NumDoc)
	}
	if strings.TrimSpace(c.Cliente.RazonSocial) == "" {
		add("falta nombre o razón social del cliente")
	}

	if len(c.Items) == 0 {
		add("el comprobante no tiene ítems")
	}
	for i, it := range c.Items {
		n := i + 1
		if strings.TrimSpace(it.Descripcion) == "" {
			add("ítem %d: falta descripción", n)
		}
		if !it.Cantidad.IsPositive() {
			add("ítem %d: la cantidad debe ser mayor a cero", n)
		}
		if it.ValorUnitario.IsNegative() {
			add("ítem %d: valor unitario negativo", n)
		}
		_, gratuito, ok := ClasificarAfectacion(it.AfectacionIGV)
		if !ok {
			add("ítem %d: afectación IGV %q no soportada", n, it.AfectacionIGV)
		}
		if it.Descuento.IsNegative() || it.Descuento.GreaterThan(it.Cantidad.Mul(it.ValorUnitario)) {
			add("ítem %d: descuento inválido (debe estar entre 0 y cantidad x valor unitario)", n)
		}
		if gratuito && it.Descuento.IsPositive() {
			add("ítem %d: una operación gratuita no lleva descuento", n)
		}
		if it.AfectacionIGV == "40" && !c.EsExportacion() {
			add("ítem %d: afectación 40 (exportación) requiere tipo de operación 02xx", n)
		}
	}

	if d := c.Detraccion; d != nil {
		if c.Tipo != TipoFactura {
			add("la detracción solo aplica a facturas")
		}
		if c.Moneda != "PEN" {
			add("detracción en %s aún no soportada (requiere tipo de cambio)", c.Moneda)
		}
		if !reCodigo54.MatchString(d.Codigo) {
			add("detracción: código %q inválido (catálogo 54, 3 dígitos)", d.Codigo)
		}
		if !d.Porcentaje.IsPositive() || d.Porcentaje.GreaterThan(cien) {
			add("detracción: porcentaje inválido")
		}
		if strings.TrimSpace(d.Cuenta) == "" {
			add("detracción: falta la cuenta del Banco de la Nación")
		}
	}
	return errors.Join(errs...)
}

// validarNota valida el bloque "nota" y devuelve el tipo del documento modificado.
func (c *Comprobante) validarNota(add func(string, ...any)) string {
	n := c.Nota
	if n == nil {
		add("las notas de crédito o débito requieren el bloque \"nota\"")
		return ""
	}
	motivos := MotivosNotaCredito
	if c.Tipo == TipoNotaDebito {
		motivos = MotivosNotaDebito
	}
	if _, ok := motivos[n.Codigo]; !ok {
		add("nota: código de motivo %q inválido", n.Codigo)
	}
	if strings.TrimSpace(n.Motivo) == "" {
		add("nota: falta la descripción del motivo")
	}
	if n.DocAfectadoTipo != TipoFactura && n.DocAfectadoTipo != TipoBoleta {
		add("nota: doc_afectado_tipo %q inválido (01 o 03)", n.DocAfectadoTipo)
	}
	m := reDocAfectado.FindStringSubmatch(strings.ToUpper(n.DocAfectado))
	if m == nil {
		add("nota: doc_afectado %q inválido (SERIE-NUMERO, p. ej. F001-1)", n.DocAfectado)
	} else {
		n.DocAfectado = strings.ToUpper(n.DocAfectado)
		if (n.DocAfectadoTipo == TipoFactura) != (m[1][0] == 'F') {
			add("nota: el documento afectado %s no corresponde al tipo %s", n.DocAfectado, n.DocAfectadoTipo)
		}
	}
	if n.Codigo == "13" {
		add("nota: el motivo 13 (corrección de cuotas) aún no está soportado")
	}
	return n.DocAfectadoTipo
}

func (c *Comprobante) validarFormaPago() error {
	fp := c.FormaPago
	switch strings.ToLower(fp.Tipo) {
	case "contado":
		if len(fp.Cuotas) > 0 {
			return errors.New("forma de pago al contado no lleva cuotas")
		}
		return nil
	case "credito":
	default:
		return fmt.Errorf("forma_pago.tipo %q inválido (contado o credito)", fp.Tipo)
	}
	if c.Tipo != TipoFactura {
		return errors.New("la forma de pago al crédito solo se informa en facturas")
	}
	if len(fp.Cuotas) == 0 {
		return errors.New("forma de pago al crédito requiere al menos una cuota")
	}
	var errs []error
	suma := decimal.Zero
	for i, q := range fp.Cuotas {
		if !q.Monto.IsPositive() {
			errs = append(errs, fmt.Errorf("cuota %d: monto debe ser mayor a cero", i+1))
		}
		if !reFecha.MatchString(q.FechaPago) || q.FechaPago <= c.FechaEmision {
			errs = append(errs, fmt.Errorf("cuota %d: fecha_pago %q debe ser posterior a la emisión (%s)", i+1, q.FechaPago, c.FechaEmision))
		}
		suma = suma.Add(q.Monto)
	}
	if !suma.Equal(c.Totales.Pendiente) {
		errs = append(errs, fmt.Errorf("la suma de cuotas (%s) debe ser igual al monto pendiente de pago (%s = total %s - detracción)",
			suma.StringFixed(2), c.Totales.Pendiente.StringFixed(2), c.Totales.Total.StringFixed(2)))
	}
	return errors.Join(errs...)
}
