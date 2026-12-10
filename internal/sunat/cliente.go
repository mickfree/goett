// Package sunat implementa el cliente de los web services SOAP de SUNAT
// (billService) y la lectura de la Constancia de Recepción (CDR).
package sunat

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/beevik/etree"
)

// Endpoints del servicio de facturas, boletas y notas.
const (
	EndpointBeta       = "https://e-beta.sunat.gob.pe/ol-ti-itcpfegem-beta/billService"
	EndpointProduccion = "https://e-factura.sunat.gob.pe/ol-ti-itcpfegem/billService"
)

// Credenciales públicas del ambiente Beta.
const (
	BetaRUC     = "20000000001"
	BetaUsuario = "MODDATOS"
	BetaClave   = "moddatos"
)

// Cliente envía comprobantes a SUNAT.
type Cliente struct {
	Endpoint string
	// Usuario es RUC + usuario secundario SOL, p. ej. 20000000001MODDATOS.
	Usuario string
	Clave   string
	HTTP    *http.Client
}

// ErrorSunat es un rechazo o excepción devuelto por SUNAT como SOAP Fault.
type ErrorSunat struct {
	Codigo  string
	Mensaje string
}

func (e *ErrorSunat) Error() string {
	return fmt.Sprintf("SUNAT %s: %s", e.Codigo, e.Mensaje)
}

// ErrorHTTP es una respuesta HTTP que no es SOAP (p. ej. 401 o 503 del balanceador).
type ErrorHTTP struct {
	Status int
	Cuerpo string
}

func (e *ErrorHTTP) Error() string {
	return fmt.Sprintf("SUNAT respondió HTTP %d: %s", e.Status, e.Cuerpo)
}

var reCodigoSunat = regexp.MustCompile(`^\d{4}$`)

// EsTransitorio indica si el error es una falla del servicio de SUNAT (no del
// comprobante) y conviene reintentar más tarde: errores de red, HTTP 401/429/5xx
// del balanceador, o SOAP Faults de servidor sin código de validación.
func EsTransitorio(err error) bool {
	var es *ErrorSunat
	if errors.As(err, &es) {
		// GRE-*: credenciales de API GRE faltantes o rechazadas; requieren revisión.
		return !reCodigoSunat.MatchString(es.Codigo) && !strings.HasPrefix(es.Codigo, "GRE-")
	}
	var eh *ErrorHTTP
	if errors.As(err, &eh) {
		return eh.Status == http.StatusUnauthorized || eh.Status == http.StatusTooManyRequests || eh.Status >= 500
	}
	var en net.Error
	return errors.As(err, &en)
}

// EnviarComprobante llama a sendBill con el ZIP del comprobante y devuelve el CDR.
func (c *Cliente) EnviarComprobante(ctx context.Context, nombreZip string, zip []byte) (*CDR, error) {
	cuerpo := fmt.Sprintf(`<ser:sendBill><fileName>%s</fileName><contentFile>%s</contentFile></ser:sendBill>`,
		html.EscapeString(nombreZip), base64.StdEncoding.EncodeToString(zip))

	resp, err := c.llamar(ctx, "urn:sendBill", cuerpo)
	if err != nil {
		return nil, err
	}
	ar := buscar(resp.Root(), "applicationResponse")
	if ar == nil {
		return nil, fmt.Errorf("respuesta de SUNAT sin applicationResponse")
	}
	cdrZip, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ar.Text()))
	if err != nil {
		return nil, fmt.Errorf("decodificando CDR: %w", err)
	}
	return LeerCDR(cdrZip)
}

// EnviarResumen llama a sendSummary (resumen diario RC o comunicación de baja RA).
// SUNAT procesa en forma asíncrona y devuelve un ticket para ConsultarTicket.
func (c *Cliente) EnviarResumen(ctx context.Context, nombreZip string, zip []byte) (string, error) {
	cuerpo := fmt.Sprintf(`<ser:sendSummary><fileName>%s</fileName><contentFile>%s</contentFile></ser:sendSummary>`,
		html.EscapeString(nombreZip), base64.StdEncoding.EncodeToString(zip))
	resp, err := c.llamar(ctx, "urn:sendSummary", cuerpo)
	if err != nil {
		return "", err
	}
	t := buscar(resp.Root(), "ticket")
	if t == nil || strings.TrimSpace(t.Text()) == "" {
		return "", fmt.Errorf("respuesta de SUNAT sin ticket")
	}
	return strings.TrimSpace(t.Text()), nil
}

// Estados de un ticket (getStatus).
const (
	TicketProcesado  = "0"  // procesado: el CDR indica aceptado o rechazado
	TicketEnProceso  = "98" // aún en proceso, volver a consultar
	TicketConErrores = "99" // procesado con errores: el CDR indica el motivo
)

type EstadoTicket struct {
	Codigo string
	CDR    *CDR // nil mientras está en proceso
}

// ConsultarTicket llama a getStatus para conocer el resultado de un sendSummary.
func (c *Cliente) ConsultarTicket(ctx context.Context, ticket string) (*EstadoTicket, error) {
	cuerpo := fmt.Sprintf(`<ser:getStatus><ticket>%s</ticket></ser:getStatus>`, html.EscapeString(ticket))
	resp, err := c.llamar(ctx, "urn:getStatus", cuerpo)
	if err != nil {
		return nil, err
	}
	st := buscar(resp.Root(), "statusCode")
	if st == nil {
		return nil, fmt.Errorf("respuesta de getStatus sin statusCode")
	}
	estado := &EstadoTicket{Codigo: strings.TrimSpace(st.Text())}
	if ct := buscar(resp.Root(), "content"); ct != nil && strings.TrimSpace(ct.Text()) != "" {
		zip, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ct.Text()))
		if err != nil {
			return nil, fmt.Errorf("decodificando CDR: %w", err)
		}
		if estado.CDR, err = LeerCDR(zip); err != nil {
			return nil, err
		}
	}
	return estado, nil
}

func (c *Cliente) llamar(ctx context.Context, accion, cuerpo string) (*etree.Document, error) {
	sobre := `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/" ` +
		`xmlns:ser="http://service.sunat.gob.pe" ` +
		`xmlns:wsse="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd">` +
		`<soapenv:Header><wsse:Security><wsse:UsernameToken>` +
		`<wsse:Username>` + html.EscapeString(c.Usuario) + `</wsse:Username>` +
		`<wsse:Password>` + html.EscapeString(c.Clave) + `</wsse:Password>` +
		`</wsse:UsernameToken></wsse:Security></soapenv:Header>` +
		`<soapenv:Body>` + cuerpo + `</soapenv:Body></soapenv:Envelope>`

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, strings.NewReader(sobre))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")
	req.Header.Set("SOAPAction", accion)

	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 90 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("conectando con SUNAT: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}

	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(data); err != nil || doc.Root() == nil {
		return nil, &ErrorHTTP{Status: res.StatusCode, Cuerpo: recortar(data)}
	}
	if f := buscar(doc.Root(), "Fault"); f != nil {
		return nil, leerFault(f)
	}
	if res.StatusCode != http.StatusOK {
		return nil, &ErrorHTTP{Status: res.StatusCode, Cuerpo: recortar(data)}
	}
	return doc, nil
}

var reCodigo = regexp.MustCompile(`(\d{4})`)

func leerFault(f *etree.Element) error {
	codigo, mensaje := "", ""
	if e := buscar(f, "faultcode"); e != nil {
		codigo = strings.TrimSpace(e.Text())
	}
	if e := buscar(f, "faultstring"); e != nil {
		mensaje = strings.TrimSpace(e.Text())
	}
	// faultcode suele venir como "soap-env:Client.0111"; a veces el código está en faultstring.
	if m := reCodigo.FindString(codigo); m != "" {
		codigo = m
	} else if m := reCodigo.FindString(mensaje); m != "" {
		codigo = m
	}
	if e := buscar(f, "message"); e != nil && strings.TrimSpace(e.Text()) != "" {
		mensaje += " - " + strings.TrimSpace(e.Text())
	}
	return &ErrorSunat{Codigo: codigo, Mensaje: mensaje}
}

// buscar devuelve el primer descendiente cuyo nombre local sea tag (ignora prefijos).
func buscar(e *etree.Element, tag string) *etree.Element {
	if e == nil {
		return nil
	}
	if e.Tag == tag {
		return e
	}
	for _, h := range e.ChildElements() {
		if r := buscar(h, tag); r != nil {
			return r
		}
	}
	return nil
}

func buscarTodos(e *etree.Element, tag string, out *[]*etree.Element) {
	for _, h := range e.ChildElements() {
		if h.Tag == tag {
			*out = append(*out, h)
		}
		buscarTodos(h, tag, out)
	}
}

func recortar(b []byte) string {
	b = bytes.TrimSpace(b)
	if len(b) > 500 {
		b = append(b[:500], "..."...)
	}
	return string(b)
}
