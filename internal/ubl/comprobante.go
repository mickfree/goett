// Package ubl genera el XML UBL 2.1 de los comprobantes según las guías de SUNAT.
//
// El XML se arma con etree (no con encoding/xml) porque permite controlar
// exactamente los prefijos de namespace (cac:, cbc:, ext:) y el orden de los
// elementos, que es lo que valida SUNAT.
package ubl

import (
	"fmt"

	"github.com/beevik/etree"
	"github.com/shopspring/decimal"

	"goett/internal/dominio"
)

const (
	nsCAC = "urn:oasis:names:specification:ubl:schema:xsd:CommonAggregateComponents-2"
	nsCBC = "urn:oasis:names:specification:ubl:schema:xsd:CommonBasicComponents-2"
	nsEXT = "urn:oasis:names:specification:ubl:schema:xsd:CommonExtensionComponents-2"

	// IDFirma es el Id del elemento ds:Signature, referenciado desde cac:Signature.
	IDFirma = "SignatureSP"
)

// tipoDoc describe las diferencias de estructura entre Invoice, CreditNote y DebitNote.
type tipoDoc struct {
	raiz, ns        string
	linea, cantidad string
	totalMonetario  string
}

var tiposDoc = map[string]tipoDoc{
	dominio.TipoFactura: {"Invoice", "urn:oasis:names:specification:ubl:schema:xsd:Invoice-2",
		"cac:InvoiceLine", "cbc:InvoicedQuantity", "cac:LegalMonetaryTotal"},
	dominio.TipoNotaCredito: {"CreditNote", "urn:oasis:names:specification:ubl:schema:xsd:CreditNote-2",
		"cac:CreditNoteLine", "cbc:CreditedQuantity", "cac:LegalMonetaryTotal"},
	dominio.TipoNotaDebito: {"DebitNote", "urn:oasis:names:specification:ubl:schema:xsd:DebitNote-2",
		"cac:DebitNoteLine", "cbc:DebitedQuantity", "cac:RequestedMonetaryTotal"},
}

func init() { tiposDoc[dominio.TipoBoleta] = tiposDoc[dominio.TipoFactura] }

// tributo describe un código del catálogo 05.
type tributo struct{ id, nombre, codigoInternacional string }

var (
	tribIGV  = tributo{"1000", "IGV", "VAT"}
	tribEXP  = tributo{"9995", "EXP", "FRE"}
	tribGRA  = tributo{"9996", "GRA", "FRE"}
	tribEXO  = tributo{"9997", "EXO", "VAT"}
	tribINA  = tributo{"9998", "INA", "FRE"}
	porGrupo = map[string]tributo{
		dominio.GrupoGravado: tribIGV, dominio.GrupoExportacion: tribEXP,
		dominio.GrupoExonerado: tribEXO, dominio.GrupoInafecto: tribINA,
	}
)

func tributoItem(it *dominio.Item) tributo {
	if it.Gratuito {
		return tribGRA
	}
	return porGrupo[it.Grupo]
}

// Construir genera el XML sin firmar de una factura, boleta, nota de crédito
// o nota de débito. El comprobante debe haber pasado por Calcular().
func Construir(c *dominio.Comprobante) (*etree.Document, error) {
	td, ok := tiposDoc[c.Tipo]
	if !ok {
		return nil, fmt.Errorf("tipo de comprobante %q no soportado", c.Tipo)
	}
	doc := etree.NewDocument()
	doc.CreateProcInst("xml", `version="1.0" encoding="UTF-8"`)

	raiz := doc.CreateElement(td.raiz)
	raiz.CreateAttr("xmlns", td.ns)
	raiz.CreateAttr("xmlns:cac", nsCAC)
	raiz.CreateAttr("xmlns:cbc", nsCBC)
	raiz.CreateAttr("xmlns:ext", nsEXT)
	contenedorFirma(raiz)

	txt(raiz, "cbc:UBLVersionID", "2.1")
	txt(raiz, "cbc:CustomizationID", "2.0")
	txt(raiz, "cbc:ID", c.IDDocumento())
	txt(raiz, "cbc:IssueDate", c.FechaEmision)
	txt(raiz, "cbc:IssueTime", c.HoraEmision)
	if !c.EsNota() {
		txt(raiz, "cbc:InvoiceTypeCode", c.Tipo).CreateAttr("listID", c.TipoOperacion)
	}
	for _, l := range c.Leyendas {
		txt(raiz, "cbc:Note", l.Texto).CreateAttr("languageLocaleID", l.Codigo)
	}
	txt(raiz, "cbc:DocumentCurrencyCode", c.Moneda)

	if c.EsNota() {
		n := c.Nota
		dr := raiz.CreateElement("cac:DiscrepancyResponse")
		txt(dr, "cbc:ReferenceID", n.DocAfectado)
		txt(dr, "cbc:ResponseCode", n.Codigo)
		txt(dr, "cbc:Description", n.Motivo)
		ref := raiz.CreateElement("cac:BillingReference").CreateElement("cac:InvoiceDocumentReference")
		txt(ref, "cbc:ID", n.DocAfectado)
		txt(ref, "cbc:DocumentTypeCode", n.DocAfectadoTipo)
	}

	firmaUBL(raiz, c.Emisor)
	emisor(raiz, c.Emisor)
	cliente(raiz, c.Cliente)

	if d := c.Detraccion; d != nil {
		pm := raiz.CreateElement("cac:PaymentMeans")
		txt(pm, "cbc:ID", "Detraccion")
		txt(pm, "cbc:PaymentMeansCode", d.MedioPago)
		txt(pm.CreateElement("cac:PayeeFinancialAccount"), "cbc:ID", d.Cuenta)

		pt := raiz.CreateElement("cac:PaymentTerms")
		txt(pt, "cbc:ID", "Detraccion")
		txt(pt, "cbc:PaymentMeansID", d.Codigo)
		txt(pt, "cbc:PaymentPercent", d.Porcentaje.String())
		monto(pt, "cbc:Amount", d.Monto, "PEN")
	}
	if c.Tipo == dominio.TipoFactura {
		formaPago(raiz, c)
	}

	totalImpuestos(raiz, c)

	lmt := raiz.CreateElement(td.totalMonetario)
	monto(lmt, "cbc:LineExtensionAmount", c.Totales.ValorVenta, c.Moneda)
	monto(lmt, "cbc:TaxInclusiveAmount", c.Totales.Total, c.Moneda)
	monto(lmt, "cbc:PayableAmount", c.Totales.Total, c.Moneda)

	for i := range c.Items {
		linea(raiz, td, i+1, &c.Items[i], c.Moneda)
	}

	doc.Indent(1)
	return doc, nil
}

func formaPago(raiz *etree.Element, c *dominio.Comprobante) {
	pt := raiz.CreateElement("cac:PaymentTerms")
	txt(pt, "cbc:ID", "FormaPago")
	if !c.FormaPago.EsCredito() {
		txt(pt, "cbc:PaymentMeansID", "Contado")
		return
	}
	txt(pt, "cbc:PaymentMeansID", "Credito")
	monto(pt, "cbc:Amount", c.Totales.Pendiente, c.Moneda)
	for i, q := range c.FormaPago.Cuotas {
		pc := raiz.CreateElement("cac:PaymentTerms")
		txt(pc, "cbc:ID", "FormaPago")
		txt(pc, "cbc:PaymentMeansID", fmt.Sprintf("Cuota%03d", i+1))
		monto(pc, "cbc:Amount", q.Monto, c.Moneda)
		txt(pc, "cbc:PaymentDueDate", q.FechaPago)
	}
}

func contenedorFirma(raiz *etree.Element) {
	raiz.CreateElement("ext:UBLExtensions").
		CreateElement("ext:UBLExtension").
		CreateElement("ext:ExtensionContent")
}

func firmaUBL(raiz *etree.Element, e dominio.Emisor) {
	s := raiz.CreateElement("cac:Signature")
	txt(s, "cbc:ID", e.RUC)
	sp := s.CreateElement("cac:SignatoryParty")
	txt(sp.CreateElement("cac:PartyIdentification"), "cbc:ID", e.RUC)
	txt(sp.CreateElement("cac:PartyName"), "cbc:Name", e.RazonSocial)
	txt(s.CreateElement("cac:DigitalSignatureAttachment").CreateElement("cac:ExternalReference"),
		"cbc:URI", "#"+IDFirma)
}

func emisor(raiz *etree.Element, e dominio.Emisor) {
	p := raiz.CreateElement("cac:AccountingSupplierParty").CreateElement("cac:Party")
	txt(p.CreateElement("cac:PartyIdentification"), "cbc:ID", e.RUC).CreateAttr("schemeID", dominio.DocRUC)
	if e.NombreComercial != "" {
		txt(p.CreateElement("cac:PartyName"), "cbc:Name", e.NombreComercial)
	}
	le := p.CreateElement("cac:PartyLegalEntity")
	txt(le, "cbc:RegistrationName", e.RazonSocial)
	d := e.Direccion
	addr := le.CreateElement("cac:RegistrationAddress")
	if d.Ubigeo != "" {
		txt(addr, "cbc:ID", d.Ubigeo)
	}
	txt(addr, "cbc:AddressTypeCode", d.CodLocal)
	optTxt(addr, "cbc:CitySubdivisionName", d.Urbanizacion)
	optTxt(addr, "cbc:CityName", d.Provincia)
	optTxt(addr, "cbc:CountrySubentity", d.Departamento)
	optTxt(addr, "cbc:District", d.Distrito)
	if d.Direccion != "" {
		txt(addr.CreateElement("cac:AddressLine"), "cbc:Line", d.Direccion)
	}
	txt(addr.CreateElement("cac:Country"), "cbc:IdentificationCode", "PE")
}

func cliente(raiz *etree.Element, cl dominio.Cliente) {
	p := raiz.CreateElement("cac:AccountingCustomerParty").CreateElement("cac:Party")
	txt(p.CreateElement("cac:PartyIdentification"), "cbc:ID", cl.NumDoc).CreateAttr("schemeID", cl.TipoDoc)
	txt(p.CreateElement("cac:PartyLegalEntity"), "cbc:RegistrationName", cl.RazonSocial)
}

func totalImpuestos(raiz *etree.Element, c *dominio.Comprobante) {
	t := c.Totales
	tt := raiz.CreateElement("cac:TaxTotal")
	monto(tt, "cbc:TaxAmount", t.IGV, c.Moneda)
	grupos := []struct {
		trib      tributo
		base, igv decimal.Decimal
	}{
		{tribIGV, t.Gravadas, t.IGV},
		{tribEXP, t.Exportacion, decimal.Zero},
		{tribGRA, t.Gratuitas, t.IGVGratuitas},
		{tribEXO, t.Exoneradas, decimal.Zero},
		{tribINA, t.Inafectas, decimal.Zero},
	}
	n := 0
	for _, g := range grupos {
		if g.base.IsZero() {
			continue
		}
		n++
		subtotal(tt, g.trib, g.base, g.igv, c.Moneda)
	}
	if n == 0 { // SUNAT exige al menos un subtotal
		subtotal(tt, tribIGV, decimal.Zero, decimal.Zero, c.Moneda)
	}
}

func subtotal(tt *etree.Element, trib tributo, base, igv decimal.Decimal, moneda string) {
	st := tt.CreateElement("cac:TaxSubtotal")
	monto(st, "cbc:TaxableAmount", base, moneda)
	monto(st, "cbc:TaxAmount", igv, moneda)
	esquema(st.CreateElement("cac:TaxCategory"), trib)
}

func linea(raiz *etree.Element, td tipoDoc, n int, it *dominio.Item, moneda string) {
	l := raiz.CreateElement(td.linea)
	txt(l, "cbc:ID", fmt.Sprint(n))
	txt(l, td.cantidad, it.Cantidad.String()).CreateAttr("unitCode", it.Unidad)
	monto(l, "cbc:LineExtensionAmount", it.ValorVenta, moneda)

	acp := l.CreateElement("cac:PricingReference").CreateElement("cac:AlternativeConditionPrice")
	precio(acp, "cbc:PriceAmount", it.PrecioUnitario, moneda)
	if it.Gratuito {
		txt(acp, "cbc:PriceTypeCode", "02") // valor referencial en operaciones no onerosas
	} else {
		txt(acp, "cbc:PriceTypeCode", "01") // precio unitario (incluye IGV)
	}

	if it.Descuento.IsPositive() {
		ac := l.CreateElement("cac:AllowanceCharge")
		txt(ac, "cbc:ChargeIndicator", "false")
		txt(ac, "cbc:AllowanceChargeReasonCode", "00") // descuento que afecta la base imponible
		txt(ac, "cbc:MultiplierFactorNumeric", it.FactorDescuento.StringFixed(5))
		monto(ac, "cbc:Amount", it.Descuento, moneda)
		monto(ac, "cbc:BaseAmount", it.ValorBruto, moneda)
	}

	tt := l.CreateElement("cac:TaxTotal")
	monto(tt, "cbc:TaxAmount", it.IGV, moneda)
	st := tt.CreateElement("cac:TaxSubtotal")
	monto(st, "cbc:TaxableAmount", it.ValorVenta, moneda)
	monto(st, "cbc:TaxAmount", it.IGV, moneda)
	cat := st.CreateElement("cac:TaxCategory")
	txt(cat, "cbc:Percent", it.PorcentajeIGV.String())
	txt(cat, "cbc:TaxExemptionReasonCode", it.AfectacionIGV)
	esquema(cat, tributoItem(it))

	item := l.CreateElement("cac:Item")
	txt(item, "cbc:Description", it.Descripcion)
	if it.Codigo != "" {
		txt(item.CreateElement("cac:SellersItemIdentification"), "cbc:ID", it.Codigo)
	}
	valor := it.ValorUnitario
	if it.Gratuito {
		valor = decimal.Zero
	}
	precio(l.CreateElement("cac:Price"), "cbc:PriceAmount", valor, moneda)
}

func esquema(cat *etree.Element, t tributo) {
	ts := cat.CreateElement("cac:TaxScheme")
	txt(ts, "cbc:ID", t.id)
	txt(ts, "cbc:Name", t.nombre)
	txt(ts, "cbc:TaxTypeCode", t.codigoInternacional)
}

// --- helpers ---

func txt(parent *etree.Element, tag, text string) *etree.Element {
	e := parent.CreateElement(tag)
	e.SetText(text)
	return e
}

func optTxt(parent *etree.Element, tag, text string) {
	if text != "" {
		txt(parent, tag, text)
	}
}

func monto(parent *etree.Element, tag string, v decimal.Decimal, moneda string) {
	txt(parent, tag, v.StringFixed(2)).CreateAttr("currencyID", moneda)
}

// precio admite hasta 10 decimales (SUNAT), con un mínimo de 2.
func precio(parent *etree.Element, tag string, v decimal.Decimal, moneda string) {
	v = v.Round(10)
	s := v.String()
	if v.Exponent() > -2 {
		s = v.StringFixed(2)
	}
	txt(parent, tag, s).CreateAttr("currencyID", moneda)
}
