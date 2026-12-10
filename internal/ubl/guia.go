package ubl

import (
	"fmt"

	"github.com/beevik/etree"

	"goett/internal/dominio"
)

const (
	nsDespatch = "urn:oasis:names:specification:ubl:schema:xsd:DespatchAdvice-2"
	nsDS       = "http://www.w3.org/2000/09/xmldsig#"
)

// ConstruirGuia genera el XML sin firmar (DespatchAdvice UBL 2.1) de una guía de
// remisión remitente (09) o transportista (31). La guía debe haber pasado por Preparar().
func ConstruirGuia(g *dominio.Guia) (*etree.Document, error) {
	if !dominio.EsGuia(g.Tipo) {
		return nil, fmt.Errorf("tipo de guía %q no soportado", g.Tipo)
	}
	remitente := g.Tipo == dominio.TipoGuiaRemitente
	t := g.Traslado

	doc := etree.NewDocument()
	doc.CreateProcInst("xml", `version="1.0" encoding="UTF-8"`)
	raiz := doc.CreateElement("DespatchAdvice")
	raiz.CreateAttr("xmlns", nsDespatch)
	raiz.CreateAttr("xmlns:cac", nsCAC)
	raiz.CreateAttr("xmlns:cbc", nsCBC)
	raiz.CreateAttr("xmlns:ext", nsEXT)
	// El validador de GRE rechaza (código 2100, sin descripción) la guía si el
	// prefijo ds de la firma no está declarado en la raíz.
	raiz.CreateAttr("xmlns:ds", nsDS)
	contenedorFirma(raiz)

	txt(raiz, "cbc:UBLVersionID", "2.1")
	txt(raiz, "cbc:CustomizationID", "2.0")
	txt(raiz, "cbc:ID", g.IDDocumento())
	txt(raiz, "cbc:IssueDate", g.FechaEmision)
	txt(raiz, "cbc:IssueTime", g.HoraEmision)
	catalogo(txt(raiz, "cbc:DespatchAdviceTypeCode", g.Tipo), "Tipo de Documento", "01")
	optTxt(raiz, "cbc:Note", g.Observaciones)

	for _, d := range g.Documentos {
		ref := raiz.CreateElement("cac:AdditionalDocumentReference")
		txt(ref, "cbc:ID", d.Numero)
		catalogo(txt(ref, "cbc:DocumentTypeCode", d.Tipo), "Documento relacionado al transporte", "61")
		txt(ref, "cbc:DocumentType", dominio.DocumentosRelacionados[d.Tipo])
		idPersona(ref.CreateElement("cac:IssuerParty").CreateElement("cac:PartyIdentification"), d.EmisorRUC, dominio.DocRUC)
	}

	firmaUBL(raiz, g.Emisor)

	// Emisor: remitente (09) o transportista (31).
	sp := raiz.CreateElement("cac:DespatchSupplierParty").CreateElement("cac:Party")
	idPersona(sp.CreateElement("cac:PartyIdentification"), g.Emisor.RUC, dominio.DocRUC)
	le := sp.CreateElement("cac:PartyLegalEntity")
	txt(le, "cbc:RegistrationName", g.Emisor.RazonSocial)
	if !remitente && g.RegistroMTC != "" {
		txt(le, "cbc:CompanyID", g.RegistroMTC)
	}

	parte(raiz.CreateElement("cac:DeliveryCustomerParty"), g.Destinatario)

	sh := raiz.CreateElement("cac:Shipment")
	txt(sh, "cbc:ID", "SUNAT_Envio")
	if remitente {
		catalogo(txt(sh, "cbc:HandlingCode", t.Motivo), "Motivo de traslado", "20")
		optTxt(sh, "cbc:HandlingInstructions", t.DescripcionMotivo)
	}
	txt(sh, "cbc:GrossWeightMeasure", t.PesoBruto.StringFixed(3)).CreateAttr("unitCode", t.UnidadPeso)
	if t.Bultos > 0 {
		txt(sh, "cbc:TotalTransportHandlingUnitQuantity", fmt.Sprint(t.Bultos))
	}
	for _, ind := range t.Indicadores {
		txt(sh, "cbc:SpecialInstructions", dominio.IndicadoresGuia[ind])
	}

	st := sh.CreateElement("cac:ShipmentStage")
	if remitente {
		catalogo(txt(st, "cbc:TransportModeCode", t.Modalidad), "Modalidad de traslado", "18")
	}
	txt(st.CreateElement("cac:TransitPeriod"), "cbc:StartDate", t.FechaInicio)
	if tr := g.Transportista; tr != nil {
		cp := st.CreateElement("cac:CarrierParty")
		idPersona(cp.CreateElement("cac:PartyIdentification"), tr.RUC, dominio.DocRUC)
		le := cp.CreateElement("cac:PartyLegalEntity")
		txt(le, "cbc:RegistrationName", tr.RazonSocial)
		optTxt(le, "cbc:CompanyID", tr.RegistroMTC)
	}
	if remitente && t.Modalidad == dominio.ModalidadPublico {
		// Fecha de entrega de los bienes al transportista (obligatoria en transporte público, error 3617).
		txt(st.CreateElement("cac:LoadingTransportEvent"), "cbc:OccurrenceDate", t.FechaInicio)
	}
	for i, c := range g.Conductores {
		dp := st.CreateElement("cac:DriverPerson")
		id := txt(dp, "cbc:ID", c.NumDoc)
		id.CreateAttr("schemeID", c.TipoDoc)
		id.CreateAttr("schemeName", "Documento de Identidad")
		id.CreateAttr("schemeAgencyName", "PE:SUNAT")
		id.CreateAttr("schemeURI", "urn:pe:gob:sunat:cpe:see:gem:catalogos:catalogo06")
		txt(dp, "cbc:FirstName", c.Nombres)
		txt(dp, "cbc:FamilyName", c.Apellidos)
		puesto := "Principal"
		if i > 0 {
			puesto = "Secundario"
		}
		txt(dp, "cbc:JobTitle", puesto)
		txt(dp.CreateElement("cac:IdentityDocumentReference"), "cbc:ID", c.Licencia)
	}

	del := sh.CreateElement("cac:Delivery")
	direccion(del.CreateElement("cac:DeliveryAddress"), g.Llegada)
	desp := del.CreateElement("cac:Despatch")
	direccion(desp.CreateElement("cac:DespatchAddress"), g.Partida)
	if g.Remitente != nil {
		parteDirecta(desp.CreateElement("cac:DespatchParty"), *g.Remitente)
	}

	if len(g.Vehiculos) > 0 {
		te := sh.CreateElement("cac:TransportHandlingUnit").CreateElement("cac:TransportEquipment")
		vehiculo(te, g.Vehiculos[0])
		for _, v := range g.Vehiculos[1:] {
			vehiculo(te.CreateElement("cac:AttachedTransportEquipment"), v)
		}
	}

	for i, it := range g.Items {
		l := raiz.CreateElement("cac:DespatchLine")
		txt(l, "cbc:ID", fmt.Sprint(i+1))
		q := txt(l, "cbc:DeliveredQuantity", it.Cantidad.String())
		q.CreateAttr("unitCode", it.Unidad)
		q.CreateAttr("unitCodeListID", "UN/ECE rec 20")
		q.CreateAttr("unitCodeListAgencyName", "United Nations Economic Commission for Europe")
		txt(l.CreateElement("cac:OrderLineReference"), "cbc:LineID", fmt.Sprint(i+1))
		item := l.CreateElement("cac:Item")
		txt(item, "cbc:Description", it.Descripcion)
		if it.Codigo != "" {
			txt(item.CreateElement("cac:SellersItemIdentification"), "cbc:ID", it.Codigo)
		}
	}

	doc.Indent(1)
	return doc, nil
}

func catalogo(e *etree.Element, nombre, num string) {
	e.CreateAttr("listAgencyName", "PE:SUNAT")
	e.CreateAttr("listName", nombre)
	e.CreateAttr("listURI", "urn:pe:gob:sunat:cpe:see:gem:catalogos:catalogo"+num)
}

func idPersona(pi *etree.Element, num, tipo string) {
	id := txt(pi, "cbc:ID", num)
	id.CreateAttr("schemeID", tipo)
	id.CreateAttr("schemeName", "Documento de Identidad")
	id.CreateAttr("schemeAgencyName", "PE:SUNAT")
	id.CreateAttr("schemeURI", "urn:pe:gob:sunat:cpe:see:gem:catalogos:catalogo06")
}

func parte(padre *etree.Element, p dominio.Persona) {
	parteDirecta(padre.CreateElement("cac:Party"), p)
}

func parteDirecta(party *etree.Element, p dominio.Persona) {
	idPersona(party.CreateElement("cac:PartyIdentification"), p.NumDoc, p.TipoDoc)
	txt(party.CreateElement("cac:PartyLegalEntity"), "cbc:RegistrationName", p.RazonSocial)
}

func direccion(a *etree.Element, p dominio.Punto) {
	id := txt(a, "cbc:ID", p.Ubigeo)
	id.CreateAttr("schemeAgencyName", "PE:INEI")
	id.CreateAttr("schemeName", "Ubigeos")
	if p.RUC != "" {
		c := txt(a, "cbc:AddressTypeCode", p.CodLocal)
		c.CreateAttr("listID", p.RUC)
		c.CreateAttr("listAgencyName", "PE:SUNAT")
		c.CreateAttr("listName", "Establecimientos anexos")
	}
	txt(a.CreateElement("cac:AddressLine"), "cbc:Line", p.Direccion)
}

func vehiculo(te *etree.Element, v dominio.Vehiculo) {
	txt(te, "cbc:ID", v.Placa)
	if v.TUC != "" {
		dr := te.CreateElement("cac:ApplicableTransportMeans")
		txt(dr, "cbc:RegistrationNationalityID", v.TUC)
	}
}
