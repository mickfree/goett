package dominio

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Tipos de guía de remisión electrónica (catálogo 01).
const (
	TipoGuiaRemitente     = "09"
	TipoGuiaTransportista = "31"
)

// EsGuia indica si el tipo corresponde a una guía de remisión electrónica.
func EsGuia(tipo string) bool { return tipo == TipoGuiaRemitente || tipo == TipoGuiaTransportista }

// Modalidad de traslado (catálogo 18).
const (
	ModalidadPublico = "01" // transporte público: lo hace un transportista
	ModalidadPrivado = "02" // transporte privado: vehículos y conductores propios
)

// MotivosTraslado es el catálogo 20.
var MotivosTraslado = map[string]string{
	"01": "Venta",
	"02": "Compra",
	"03": "Venta con entrega a terceros",
	"04": "Traslado entre establecimientos de la misma empresa",
	"05": "Consignación",
	"06": "Devolución",
	"07": "Recojo de bienes transformados",
	"08": "Importación",
	"09": "Exportación",
	"13": "Otros",
	"14": "Venta sujeta a confirmación del comprador",
	"17": "Traslado de bienes para transformación",
	"18": "Traslado emisor itinerante CP",
	"19": "Traslado a zona primaria",
}

// DocumentosRelacionados es el catálogo 61 (los más usados).
var DocumentosRelacionados = map[string]string{
	"01": "Factura",
	"03": "Boleta de Venta",
	"04": "Liquidación de Compra",
	"09": "Guía de Remisión Remitente",
	"12": "Ticket o cinta emitido por máquina registradora",
	"31": "Guía de Remisión Transportista",
	"48": "Comprobante de Operaciones - Ley N° 29972",
	"49": "Constancia de Depósito - IVAP (Ley 28211)",
	"50": "Declaración Aduanera de Mercancías",
	"52": "Declaración Simplificada (DS)",
	"65": "Autorización de Circulación para transportar MATPEL - Callao",
	"66": "Autorización de Circulación para transporte de carga y mercancías en Lima Metropolitana",
	"67": "Permiso de Operación Especial para el servicio de transporte de MATPEL - MTC",
	"68": "Habilitación Sanitaria de Transporte Terrestre de Productos Pesqueros y Acuícolas",
	"69": "Permiso / Autorización de operación de transporte de mercancías",
	"71": "Resolución de Adjudicación de bienes - SUNAT",
	"72": "Resolución de Comiso de bienes - SUNAT",
	"73": "Guía de Transporte Forestal o de Fauna - SERFOR",
	"74": "Guía de Tránsito - SUCAMEC",
	"75": "Autorización para operar como empresa de Saneamiento - SUNASS",
	"76": "Manifiesto de Provisiones - SUNAT",
	"77": "Manifiesto de Carga - SUNAT",
	"78": "Formulario Virtual N° 1662 - SUNAT",
	"80": "Constancia de Depósito - Detracción",
	"81": "Código de autorización emitida por el SCOP",
	"82": "Declaración jurada de mudanza",
}

// Indicadores de la guía (cbc:SpecialInstructions), por nombre corto.
var IndicadoresGuia = map[string]string{
	"vehiculo_m1l":            "SUNAT_Envio_IndicadorTrasladoVehiculoM1L",
	"retorno_vehiculo_vacio":  "SUNAT_Envio_IndicadorRetornoVehiculoVacio",
	"retorno_envases_vacios":  "SUNAT_Envio_IndicadorRetornoVehiculoEnvaseVacio",
	"transbordo_programado":   "SUNAT_Envio_IndicadorTransbordoProgramado",
	"traslado_total_dam_ds":   "SUNAT_Envio_IndicadorTrasladoTotalDAMoDS",
	"vehiculo_conductores_tr": "SUNAT_Envio_IndicadorVehiculoConductoresTransp",
}

// Persona es un destinatario, remitente o transportista.
type Persona struct {
	TipoDoc     string `json:"tipo_doc"` // catálogo 06
	NumDoc      string `json:"num_doc"`
	RazonSocial string `json:"razon_social"`
}

type DocRelacionado struct {
	Tipo   string `json:"tipo"`   // catálogo 61
	Numero string `json:"numero"` // p. ej. F001-1
	// RUC del emisor del documento; por defecto, el emisor de la guía.
	EmisorRUC string `json:"emisor_ruc"`
}

type Transportista struct {
	RUC         string `json:"ruc"`
	RazonSocial string `json:"razon_social"`
	RegistroMTC string `json:"registro_mtc"`
}

type Vehiculo struct {
	Placa string `json:"placa"`
	// TUC: tarjeta única de circulación o certificado de habilitación vehicular (opcional).
	TUC string `json:"tuc"`
}

type Conductor struct {
	TipoDoc   string `json:"tipo_doc"` // catálogo 06; por defecto 1 (DNI)
	NumDoc    string `json:"num_doc"`
	Nombres   string `json:"nombres"`
	Apellidos string `json:"apellidos"`
	Licencia  string `json:"licencia"`
}

// Punto es el punto de partida o de llegada.
type Punto struct {
	Ubigeo    string `json:"ubigeo"`
	Direccion string `json:"direccion"`
	// RUC y CodLocal identifican el establecimiento (obligatorios en traslados
	// entre establecimientos de la misma empresa, motivo 04).
	RUC      string `json:"ruc"`
	CodLocal string `json:"cod_local"`
}

type Traslado struct {
	Motivo            string `json:"motivo"`             // catálogo 20 (solo remitente)
	DescripcionMotivo string `json:"descripcion_motivo"` // obligatorio con motivo 13
	Modalidad         string `json:"modalidad"`          // catálogo 18 (solo remitente)
	// FechaInicio: inicio del traslado (privado) o entrega al transportista (público).
	FechaInicio string          `json:"fecha_inicio"`
	PesoBruto   decimal.Decimal `json:"peso_bruto"`
	UnidadPeso  string          `json:"unidad_peso"` // KGM (por defecto) o TNE
	Bultos      int             `json:"bultos"`      // solo importación (motivo 08)
	Indicadores []string        `json:"indicadores"` // ver IndicadoresGuia
}

type ItemGuia struct {
	Codigo      string          `json:"codigo"`
	Descripcion string          `json:"descripcion"`
	Unidad      string          `json:"unidad"` // catálogo 03; por defecto NIU
	Cantidad    decimal.Decimal `json:"cantidad"`
}

// Guia es una guía de remisión electrónica remitente (09) o transportista (31).
type Guia struct {
	Tipo          string   `json:"tipo"`
	Serie         string   `json:"serie"`
	Numero        int64    `json:"numero"`
	FechaEmision  string   `json:"fecha_emision"`
	HoraEmision   string   `json:"hora_emision"`
	Observaciones string   `json:"observaciones"`
	Emisor        Emisor   `json:"emisor"`
	Destinatario  Persona  `json:"destinatario"`
	Remitente     *Persona `json:"remitente"` // solo transportista
	// RegistroMTC del emisor (solo guía transportista).
	RegistroMTC   string           `json:"registro_mtc"`
	Documentos    []DocRelacionado `json:"documentos_relacionados"`
	Traslado      Traslado         `json:"traslado"`
	Transportista *Transportista   `json:"transportista"` // remitente con modalidad pública
	Vehiculos     []Vehiculo       `json:"vehiculos"`     // el primero es el principal
	Conductores   []Conductor      `json:"conductores"`   // el primero es el principal
	Partida       Punto            `json:"partida"`
	Llegada       Punto            `json:"llegada"`
	Items         []ItemGuia       `json:"items"`
}

func (g *Guia) NombreArchivo() string {
	return fmt.Sprintf("%s-%s-%s-%d", g.Emisor.RUC, g.Tipo, g.Serie, g.Numero)
}

func (g *Guia) IDDocumento() string { return fmt.Sprintf("%s-%d", g.Serie, g.Numero) }

// TieneIndicador indica si la guía lleva el indicador (nombre corto de IndicadoresGuia).
func (g *Guia) TieneIndicador(nombre string) bool {
	for _, i := range g.Traslado.Indicadores {
		if i == nombre {
			return true
		}
	}
	return false
}

var (
	reSerieRemitente     = regexp.MustCompile(`^T[A-Z0-9]{3}$`)
	reSerieTransportista = regexp.MustCompile(`^V[A-Z0-9]{3}$`)
	reUbigeo             = regexp.MustCompile(`^\d{6}$`)
	rePlaca              = regexp.MustCompile(`^[A-Z0-9]{6,8}$`)
	reCodLocal           = regexp.MustCompile(`^\d{4}$`)
	reDNI                = regexp.MustCompile(`^\d{8}$`)
	reLicencia           = regexp.MustCompile(`^[A-Z0-9]{9,10}$`)
	reDocRelacionado     = regexp.MustCompile(`^[A-Z0-9-]{1,30}$`)
)

// Preparar completa valores por defecto y valida la guía.
func (g *Guia) Preparar(ahora time.Time) error {
	g.completarDefaults(ahora)
	return g.validar()
}

func (g *Guia) completarDefaults(ahora time.Time) {
	ahora = ahora.In(time.FixedZone("America/Lima", -5*3600))
	if g.FechaEmision == "" {
		g.FechaEmision = ahora.Format("2006-01-02")
	}
	if g.HoraEmision == "" {
		g.HoraEmision = ahora.Format("15:04:05")
	}
	g.Serie = strings.ToUpper(strings.TrimSpace(g.Serie))
	t := &g.Traslado
	if t.UnidadPeso == "" {
		t.UnidadPeso = "KGM"
	}
	if t.FechaInicio == "" {
		t.FechaInicio = g.FechaEmision
	}
	// Con motivo 13 (otros) la descripción la debe dar el emisor.
	if t.Motivo != "" && t.Motivo != "13" && t.DescripcionMotivo == "" {
		t.DescripcionMotivo = MotivosTraslado[t.Motivo]
	}
	for i := range g.Items {
		if g.Items[i].Unidad == "" {
			g.Items[i].Unidad = "NIU"
		}
	}
	for i := range g.Vehiculos {
		g.Vehiculos[i].Placa = normalizarPlaca(g.Vehiculos[i].Placa)
	}
	for i := range g.Conductores {
		c := &g.Conductores[i]
		if c.TipoDoc == "" {
			c.TipoDoc = DocDNI
		}
		c.Licencia = strings.ToUpper(strings.TrimSpace(c.Licencia))
	}
	for i := range g.Documentos {
		d := &g.Documentos[i]
		d.Numero = strings.ToUpper(strings.TrimSpace(d.Numero))
		if d.EmisorRUC == "" {
			d.EmisorRUC = g.Emisor.RUC
		}
	}
	for _, p := range []*Punto{&g.Partida, &g.Llegada} {
		if p.RUC != "" && p.CodLocal == "" {
			p.CodLocal = "0000"
		}
	}
}

// RUCValido verifica formato y dígito verificador (módulo 11) de un RUC.
func RUCValido(ruc string) bool {
	if !reRUC.MatchString(ruc) {
		return false
	}
	pesos := []int{5, 4, 3, 2, 7, 6, 5, 4, 3, 2}
	suma := 0
	for i, p := range pesos {
		suma += int(ruc[i]-'0') * p
	}
	dv := 11 - suma%11
	if dv >= 10 {
		dv -= 10
	}
	return int(ruc[10]-'0') == dv
}

// ReemplazarRUC cambia el RUC del emisor (y sus apariciones como destinatario,
// establecimiento o emisor de documentos relacionados) por otro. Se usa en Beta.
func (g *Guia) ReemplazarRUC(nuevo string) {
	viejo := g.Emisor.RUC
	g.Emisor.RUC = nuevo
	if g.Destinatario.TipoDoc == DocRUC && g.Destinatario.NumDoc == viejo {
		g.Destinatario.NumDoc = nuevo
	}
	for _, p := range []*Punto{&g.Partida, &g.Llegada} {
		if p.RUC == viejo {
			p.RUC = nuevo
		}
	}
	for i := range g.Documentos {
		if g.Documentos[i].EmisorRUC == viejo {
			g.Documentos[i].EmisorRUC = nuevo
		}
	}
}

func normalizarPlaca(p string) string {
	return strings.NewReplacer("-", "", " ", "").Replace(strings.ToUpper(p))
}

func (g *Guia) validar() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	t := g.Traslado

	switch g.Tipo {
	case TipoGuiaRemitente:
		if !reSerieRemitente.MatchString(g.Serie) {
			add("serie %q inválida: la guía remitente usa series T + 3 caracteres (p. ej. T001)", g.Serie)
		}
	case TipoGuiaTransportista:
		if !reSerieTransportista.MatchString(g.Serie) {
			add("serie %q inválida: la guía transportista usa series V + 3 caracteres (p. ej. V001)", g.Serie)
		}
	default:
		add("tipo de guía %q no soportado (09 remitente o 31 transportista)", g.Tipo)
	}
	if g.Numero < 1 || g.Numero > 99999999 {
		add("número %d fuera de rango (1 a 99999999)", g.Numero)
	}
	if !reFecha.MatchString(g.FechaEmision) {
		add("fecha_emision %q inválida (YYYY-MM-DD)", g.FechaEmision)
	}
	if !reHora.MatchString(g.HoraEmision) {
		add("hora_emision %q inválida (HH:MM:SS)", g.HoraEmision)
	}
	if len(g.Observaciones) > 250 {
		add("observaciones: máximo 250 caracteres")
	}
	if !RUCValido(g.Emisor.RUC) {
		add("RUC del emisor %q inválido", g.Emisor.RUC)
	}
	if strings.TrimSpace(g.Emisor.RazonSocial) == "" {
		add("falta razón social del emisor")
	}
	validarPersona("destinatario", g.Destinatario, add)

	for i, d := range g.Documentos {
		if _, ok := DocumentosRelacionados[d.Tipo]; !ok {
			add("documento relacionado %d: tipo %q no soportado (catálogo 61)", i+1, d.Tipo)
		}
		if !reDocRelacionado.MatchString(d.Numero) {
			add("documento relacionado %d: número %q inválido", i+1, d.Numero)
		}
		if !RUCValido(d.EmisorRUC) {
			add("documento relacionado %d: RUC del emisor %q inválido", i+1, d.EmisorRUC)
		}
	}

	// Traslado
	if !reFecha.MatchString(t.FechaInicio) {
		add("traslado.fecha_inicio %q inválida (YYYY-MM-DD)", t.FechaInicio)
	} else if t.FechaInicio < g.FechaEmision {
		add("traslado.fecha_inicio (%s) no puede ser anterior a la emisión (%s)", t.FechaInicio, g.FechaEmision)
	}
	if !t.PesoBruto.IsPositive() {
		add("traslado.peso_bruto debe ser mayor a cero")
	} else if t.PesoBruto.Exponent() < -10 {
		add("traslado.peso_bruto: máximo 10 decimales")
	}
	if t.UnidadPeso != "KGM" && t.UnidadPeso != "TNE" {
		add("traslado.unidad_peso %q inválida (KGM o TNE)", t.UnidadPeso)
	}
	if t.Bultos < 0 {
		add("traslado.bultos no puede ser negativo")
	}
	for _, ind := range t.Indicadores {
		if _, ok := IndicadoresGuia[ind]; !ok {
			add("traslado: indicador %q desconocido", ind)
		}
	}
	m1l := g.TieneIndicador("vehiculo_m1l")

	if g.Tipo == TipoGuiaRemitente {
		g.validarRemitente(m1l, add)
	} else if g.Tipo == TipoGuiaTransportista {
		g.validarTransportista(m1l, add)
	}

	for i, v := range g.Vehiculos {
		if !rePlaca.MatchString(v.Placa) {
			add("vehículo %d: placa %q inválida (6 a 8 letras o números, sin guiones)", i+1, v.Placa)
		}
	}
	if len(g.Vehiculos) > 3 {
		add("máximo 3 vehículos (1 principal y 2 secundarios)")
	}
	if len(g.Conductores) > 3 {
		add("máximo 3 conductores (1 principal y 2 secundarios)")
	}
	for i, c := range g.Conductores {
		n := i + 1
		if c.TipoDoc == DocDNI && !reDNI.MatchString(c.NumDoc) {
			add("conductor %d: DNI %q inválido", n, c.NumDoc)
		} else if strings.TrimSpace(c.NumDoc) == "" {
			add("conductor %d: falta el número de documento", n)
		}
		if strings.TrimSpace(c.Nombres) == "" || strings.TrimSpace(c.Apellidos) == "" {
			add("conductor %d: faltan nombres o apellidos", n)
		}
		if !reLicencia.MatchString(c.Licencia) {
			add("conductor %d: licencia de conducir %q inválida (9 o 10 caracteres)", n, c.Licencia)
		}
	}

	validarPunto("partida", g.Partida, add)
	validarPunto("llegada", g.Llegada, add)

	if len(g.Items) == 0 {
		add("la guía no tiene ítems")
	}
	for i, it := range g.Items {
		if strings.TrimSpace(it.Descripcion) == "" {
			add("ítem %d: falta descripción", i+1)
		}
		if !it.Cantidad.IsPositive() {
			add("ítem %d: la cantidad debe ser mayor a cero", i+1)
		}
	}
	return errors.Join(errs...)
}

func (g *Guia) validarRemitente(m1l bool, add func(string, ...any)) {
	t := g.Traslado
	if _, ok := MotivosTraslado[t.Motivo]; !ok {
		add("traslado.motivo %q inválido (catálogo 20)", t.Motivo)
	}
	if t.Motivo == "13" && strings.TrimSpace(t.DescripcionMotivo) == "" {
		add("traslado.descripcion_motivo es obligatoria con motivo 13 (otros)")
	}
	if t.Bultos > 0 && t.Motivo != "08" {
		add("traslado.bultos solo se informa en importación (motivo 08)")
	}
	if g.Remitente != nil {
		add("la guía remitente no lleva el bloque \"remitente\" (el remitente es el emisor)")
	}
	if g.RegistroMTC != "" {
		add("registro_mtc solo aplica a la guía transportista (en la remitente va en transportista.registro_mtc)")
	}
	if t.Motivo == "04" || t.Motivo == "18" {
		if g.Destinatario.NumDoc != g.Emisor.RUC {
			add("con motivo %s el destinatario debe ser el mismo emisor (RUC %s)", t.Motivo, g.Emisor.RUC)
		}
		for _, p := range []struct {
			nombre string
			p      Punto
		}{{"partida", g.Partida}, {"llegada", g.Llegada}} {
			if p.p.RUC == "" {
				add("con motivo %s, %s requiere ruc y cod_local del establecimiento", t.Motivo, p.nombre)
			}
		}
	}

	switch t.Modalidad {
	case ModalidadPublico:
		tr := g.Transportista
		if tr == nil {
			add("transporte público (modalidad 01) requiere el bloque \"transportista\"")
		} else {
			if !RUCValido(tr.RUC) {
				add("transportista: RUC %q inválido", tr.RUC)
			}
			if strings.TrimSpace(tr.RazonSocial) == "" {
				add("transportista: falta razón social")
			}
			if tr.RUC == g.Emisor.RUC {
				add("transportista: en transporte público el transportista no puede ser el emisor")
			}
		}
		if !g.TieneIndicador("vehiculo_conductores_tr") && (len(g.Vehiculos) > 0 || len(g.Conductores) > 0) {
			add("en transporte público los vehículos y conductores solo se informan con el indicador vehiculo_conductores_tr")
		}
	case ModalidadPrivado:
		if g.Transportista != nil {
			add("transporte privado (modalidad 02) no lleva el bloque \"transportista\"")
		}
		if !m1l {
			if len(g.Vehiculos) == 0 {
				add("transporte privado requiere al menos un vehículo (o el indicador vehiculo_m1l)")
			}
			if len(g.Conductores) == 0 {
				add("transporte privado requiere al menos un conductor (o el indicador vehiculo_m1l)")
			}
		}
	default:
		add("traslado.modalidad %q inválida (01 público o 02 privado)", t.Modalidad)
	}
}

func (g *Guia) validarTransportista(m1l bool, add func(string, ...any)) {
	t := g.Traslado
	if t.Motivo != "" || t.Modalidad != "" {
		add("la guía transportista no lleva traslado.motivo ni traslado.modalidad")
	}
	if g.Transportista != nil {
		add("la guía transportista no lleva el bloque \"transportista\" (el transportista es el emisor)")
	}
	if g.Remitente == nil {
		add("la guía transportista requiere el bloque \"remitente\"")
	} else {
		validarPersona("remitente", *g.Remitente, add)
	}
	if m1l {
		add("el indicador vehiculo_m1l no aplica a la guía transportista")
	}
	if len(g.Vehiculos) == 0 {
		add("la guía transportista requiere al menos un vehículo")
	}
	if len(g.Conductores) == 0 {
		add("la guía transportista requiere al menos un conductor")
	}
}

func validarPersona(nombre string, p Persona, add func(string, ...any)) {
	switch p.TipoDoc {
	case DocRUC:
		if !RUCValido(p.NumDoc) {
			add("%s: RUC %q inválido", nombre, p.NumDoc)
		}
	case DocDNI:
		if len(p.NumDoc) != 8 {
			add("%s: DNI %q inválido", nombre, p.NumDoc)
		}
	case "0", "4", "7", "A", "B", "C", "D", "E", "F", "G":
		if strings.TrimSpace(p.NumDoc) == "" {
			add("%s: falta el número de documento", nombre)
		}
	default:
		add("%s: tipo_doc %q inválido (catálogo 06)", nombre, p.TipoDoc)
	}
	if strings.TrimSpace(p.RazonSocial) == "" {
		add("%s: falta nombre o razón social", nombre)
	}
}

func validarPunto(nombre string, p Punto, add func(string, ...any)) {
	if !reUbigeo.MatchString(p.Ubigeo) {
		add("%s: ubigeo %q inválido (6 dígitos)", nombre, p.Ubigeo)
	}
	if l := len(strings.TrimSpace(p.Direccion)); l < 3 || l > 500 {
		add("%s: dirección obligatoria (3 a 500 caracteres)", nombre)
	}
	if p.RUC != "" {
		if !RUCValido(p.RUC) {
			add("%s: RUC %q inválido", nombre, p.RUC)
		}
		if !reCodLocal.MatchString(p.CodLocal) {
			add("%s: cod_local %q inválido (4 dígitos)", nombre, p.CodLocal)
		}
	}
}
