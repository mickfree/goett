package ubl

import (
	"fmt"

	"github.com/beevik/etree"
	"github.com/shopspring/decimal"

	"goett/internal/dominio"
)

const (
	nsSummary = "urn:sunat:names:specification:ubl:peru:schema:xsd:SummaryDocuments-1"
	nsVoided  = "urn:sunat:names:specification:ubl:peru:schema:xsd:VoidedDocuments-1"
	nsSAC     = "urn:sunat:names:specification:ubl:peru:schema:xsd:SunatAggregateComponents-1"
)

func raizSunat(doc *etree.Document, tag, ns string) *etree.Element {
	doc.CreateProcInst("xml", `version="1.0" encoding="UTF-8"`)
	r := doc.CreateElement(tag)
	r.CreateAttr("xmlns", ns)
	r.CreateAttr("xmlns:cac", nsCAC)
	r.CreateAttr("xmlns:cbc", nsCBC)
	r.CreateAttr("xmlns:ext", nsEXT)
	r.CreateAttr("xmlns:sac", nsSAC)
	contenedorFirma(r)
	return r
}

// emisorSunat es el formato de emisor de los documentos propios de SUNAT (RC, RA).
func emisorSunat(r *etree.Element, e dominio.Emisor) {
	p := r.CreateElement("cac:AccountingSupplierParty")
	txt(p, "cbc:CustomerAssignedAccountID", e.RUC)
	txt(p, "cbc:AdditionalAccountID", dominio.DocRUC)
	txt(p.CreateElement("cac:Party").CreateElement("cac:PartyLegalEntity"), "cbc:RegistrationName", e.RazonSocial)
}

// ConstruirResumen genera el resumen diario (SummaryDocuments) sin firmar.
func ConstruirResumen(rs *dominio.Resumen) *etree.Document {
	doc := etree.NewDocument()
	r := raizSunat(doc, "SummaryDocuments", nsSummary)
	txt(r, "cbc:UBLVersionID", "2.0")
	txt(r, "cbc:CustomizationID", "1.1")
	txt(r, "cbc:ID", rs.ID())
	txt(r, "cbc:ReferenceDate", rs.FechaReferencia)
	txt(r, "cbc:IssueDate", rs.FechaGeneracion)
	firmaUBL(r, rs.Emisor)
	emisorSunat(r, rs.Emisor)

	for i, l := range rs.Lineas {
		c := l.Comprobante
		t := c.Totales
		sl := r.CreateElement("sac:SummaryDocumentsLine")
		txt(sl, "cbc:LineID", fmt.Sprint(i+1))
		txt(sl, "cbc:DocumentTypeCode", c.Tipo)
		txt(sl, "cbc:ID", c.IDDocumento())
		cp := sl.CreateElement("cac:AccountingCustomerParty")
		txt(cp, "cbc:CustomerAssignedAccountID", c.Cliente.NumDoc)
		txt(cp, "cbc:AdditionalAccountID", c.Cliente.TipoDoc)
		if c.EsNota() {
			ref := sl.CreateElement("cac:BillingReference").CreateElement("cac:InvoiceDocumentReference")
			txt(ref, "cbc:ID", c.Nota.DocAfectado)
			txt(ref, "cbc:DocumentTypeCode", c.Nota.DocAfectadoTipo)
		}
		txt(sl.CreateElement("cac:Status"), "cbc:ConditionCode", l.Estado)
		monto(sl, "sac:TotalAmount", t.Total, c.Moneda)

		pagos := []struct {
			codigo string
			valor  decimal.Decimal
		}{
			{"01", t.Gravadas}, {"02", t.Exoneradas}, {"03", t.Inafectas},
			{"04", t.Exportacion}, {"05", t.Gratuitas},
		}
		n := 0
		for _, p := range pagos {
			if p.valor.IsZero() {
				continue
			}
			n++
			bp := sl.CreateElement("sac:BillingPayment")
			monto(bp, "cbc:PaidAmount", p.valor, c.Moneda)
			txt(bp, "cbc:InstructionID", p.codigo)
		}
		if n == 0 {
			bp := sl.CreateElement("sac:BillingPayment")
			monto(bp, "cbc:PaidAmount", decimal.Zero, c.Moneda)
			txt(bp, "cbc:InstructionID", "01")
		}

		tt := sl.CreateElement("cac:TaxTotal")
		monto(tt, "cbc:TaxAmount", t.IGV, c.Moneda)
		st := tt.CreateElement("cac:TaxSubtotal")
		monto(st, "cbc:TaxableAmount", t.Gravadas, c.Moneda)
		monto(st, "cbc:TaxAmount", t.IGV, c.Moneda)
		cat := st.CreateElement("cac:TaxCategory")
		txt(cat, "cbc:Percent", dominio.TasaIGV.Shift(2).String()) // obligatorio (error 2992)
		esquema(cat, tribIGV)
	}
	doc.Indent(1)
	return doc
}

// ConstruirBaja genera la comunicación de baja (VoidedDocuments) sin firmar.
func ConstruirBaja(b *dominio.Baja) *etree.Document {
	doc := etree.NewDocument()
	r := raizSunat(doc, "VoidedDocuments", nsVoided)
	txt(r, "cbc:UBLVersionID", "2.0")
	txt(r, "cbc:CustomizationID", "1.0")
	txt(r, "cbc:ID", b.ID())
	txt(r, "cbc:ReferenceDate", b.FechaReferencia)
	txt(r, "cbc:IssueDate", b.FechaGeneracion)
	firmaUBL(r, b.Emisor)
	emisorSunat(r, b.Emisor)
	for i, l := range b.Lineas {
		vl := r.CreateElement("sac:VoidedDocumentsLine")
		txt(vl, "cbc:LineID", fmt.Sprint(i+1))
		txt(vl, "cbc:DocumentTypeCode", l.Tipo)
		txt(vl, "sac:DocumentSerialID", l.Serie)
		txt(vl, "sac:DocumentNumberID", fmt.Sprint(l.Numero))
		txt(vl, "sac:VoidReasonDescription", l.Motivo)
	}
	doc.Indent(1)
	return doc
}
