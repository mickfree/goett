package ubl

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goett/internal/dominio"
)

func construirGuia(t *testing.T, archivo string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "guias", archivo))
	if err != nil {
		t.Fatal(err)
	}
	var g dominio.Guia
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	if err := g.Preparar(time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	doc, err := ConstruirGuia(&g)
	if err != nil {
		t.Fatal(err)
	}
	s, err := doc.WriteToString()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// enOrden verifica que los fragmentos aparezcan en ese orden (el XSD de UBL exige el orden).
func enOrden(t *testing.T, xml string, partes ...string) {
	t.Helper()
	pos := 0
	for _, p := range partes {
		i := strings.Index(xml[pos:], p)
		if i < 0 {
			t.Fatalf("no se encontró %q (o está fuera de orden)", p)
		}
		pos += i + len(p)
	}
}

func TestGuiaRemitentePrivado(t *testing.T) {
	x := construirGuia(t, "remitente-privado.json")
	// Sin xmlns:ds en la raíz, el validador de GRE rechaza con 2100.
	if !strings.Contains(x, `xmlns:ds="http://www.w3.org/2000/09/xmldsig#"`) {
		t.Error("falta xmlns:ds en la raíz")
	}
	enOrden(t, x, "<ext:UBLExtensions>", "<cbc:UBLVersionID>2.1<", "<cbc:CustomizationID>2.0<", "<cbc:ID>T001-1<",
		"<cbc:IssueDate>", "<cbc:IssueTime>", ">09</cbc:DespatchAdviceTypeCode>", "<cbc:Note>",
		"<cac:AdditionalDocumentReference>", "<cac:Signature>", "<cac:DespatchSupplierParty>", "<cac:DeliveryCustomerParty>",
		"<cac:Shipment>", ">SUNAT_Envio<", ">01</cbc:HandlingCode>", "<cbc:GrossWeightMeasure unitCode=\"KGM\">120.500<",
		"<cac:ShipmentStage>", ">02</cbc:TransportModeCode>", "<cbc:StartDate>2026-12-09<", "<cac:DriverPerson>",
		"<cbc:JobTitle>Principal<", "<cac:Delivery>", "<cac:DeliveryAddress>", ">040101<", "<cac:Despatch>",
		"<cac:DespatchAddress>", ">150101<", "<cac:TransportHandlingUnit>", "<cbc:ID>ABC123<", "<cac:DespatchLine>")
	if strings.Contains(x, "CarrierParty") || strings.Contains(x, "LoadingTransportEvent") {
		t.Error("el transporte privado no lleva transportista ni fecha de entrega al transportista")
	}
}

func TestGuiaRemitentePublico(t *testing.T) {
	x := construirGuia(t, "remitente-publico.json")
	// Sin LoadingTransportEvent, SUNAT rechaza el transporte público con 3617.
	enOrden(t, x, ">01</cbc:TransportModeCode>", "<cac:TransitPeriod>", "<cac:CarrierParty>",
		"<cbc:CompanyID>1234567890<", "</cac:CarrierParty>", "<cac:LoadingTransportEvent>", "<cbc:OccurrenceDate>2026-12-09<")
	if strings.Contains(x, "DriverPerson") || strings.Contains(x, "TransportHandlingUnit") {
		t.Error("el transporte público sin indicador no lleva conductores ni vehículos")
	}
}

func TestGuiaEstablecimientos(t *testing.T) {
	x := construirGuia(t, "remitente-establecimientos.json")
	enOrden(t, x, ">SUNAT_Envio_IndicadorTrasladoVehiculoM1L<", "<cac:DeliveryAddress>",
		`listID="20000000001"`, ">0001</cbc:AddressTypeCode>", "<cac:DespatchAddress>", ">0000</cbc:AddressTypeCode>")
}

func TestGuiaTransportista(t *testing.T) {
	x := construirGuia(t, "transportista.json")
	enOrden(t, x, ">31</cbc:DespatchAdviceTypeCode>", ">09</cbc:DocumentTypeCode>", "<cac:DespatchSupplierParty>",
		"<cbc:CompanyID>1234567890<", "<cac:DeliveryCustomerParty>", "<cac:Shipment>", "<cbc:GrossWeightMeasure",
		"<cac:ShipmentStage>", "<cac:DriverPerson>", "<cac:DespatchAddress>", "<cac:DespatchParty>", ">20100070970<",
		"<cac:TransportEquipment>", "<cbc:ID>XYZ987<", "<cbc:RegistrationNationalityID>15M21028217E<",
		"<cac:AttachedTransportEquipment>", "<cbc:ID>C4R123<")
	if strings.Contains(x, "HandlingCode") || strings.Contains(x, "TransportModeCode") {
		t.Error("la guía transportista no lleva motivo ni modalidad")
	}
}
