package sunat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Guía de remisión electrónica (GRE): SUNAT la recibe por una API REST con
// OAuth2 (no por el billService SOAP). El envío es asíncrono: devuelve un
// ticket que se consulta hasta obtener el CDR.

// URLs de producción de SUNAT.
const (
	GRESeguridadProduccion = "https://api-seguridad.sunat.gob.pe/v1"
	GREApiProduccion       = "https://api-cpe.sunat.gob.pe/v1"
)

// SUNAT no tiene ambiente de pruebas para la GRE. En Beta se usa el servidor
// de pruebas gratuito de Nubefact, que replica la API de SUNAT (validación XSD
// y parte de las reglas XSL; producción es más estricta).
const (
	GRESeguridadPruebas = "https://gre-test.nubefact.com/v1"
	GREApiPruebas       = "https://gre-test.nubefact.com/v1"

	GREPruebasClientID     = "test-85e5b0ae-255c-4891-a595-0b98c65c9854"
	GREPruebasClientSecret = "test-Hty/M6QshYvPgItX2P0+Kw=="
	GREPruebasClave        = "MODDATOS"
	// En pruebas el usuario es RUC del emisor + MODDATOS.
	GREPruebasSufijoUsuario = "MODDATOS"
)

// ClienteGRE consume la API REST de GRE de SUNAT. Guarda el token y lo renueva
// antes de que venza; es seguro usarlo desde varias goroutines.
type ClienteGRE struct {
	URLSeguridad string // p. ej. GRESeguridadProduccion
	URLApi       string // p. ej. GREApiProduccion
	ClientID     string
	ClientSecret string
	// Usuario es RUC + usuario secundario SOL (en pruebas, RUC + MODDATOS).
	Usuario string
	Clave   string
	HTTP    *http.Client

	mu    sync.Mutex
	token string
	vence time.Time
	ahora func() time.Time // para pruebas
}

// NuevoClienteGREPruebas devuelve un cliente para el servidor de pruebas de Nubefact.
func NuevoClienteGREPruebas(ruc string) *ClienteGRE {
	return &ClienteGRE{
		URLSeguridad: GRESeguridadPruebas, URLApi: GREApiPruebas,
		ClientID: GREPruebasClientID, ClientSecret: GREPruebasClientSecret,
		Usuario: ruc + GREPruebasSufijoUsuario, Clave: GREPruebasClave,
	}
}

func (c *ClienteGRE) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 90 * time.Second}
}

func (c *ClienteGRE) reloj() time.Time {
	if c.ahora != nil {
		return c.ahora()
	}
	return time.Now()
}

// obtenerToken devuelve un token vigente, pidiendo uno nuevo si hace falta.
func (c *ClienteGRE) obtenerToken(ctx context.Context, renovar bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !renovar && c.token != "" && c.reloj().Before(c.vence) {
		return c.token, nil
	}
	if c.ClientID == "" || c.ClientSecret == "" {
		return "", &ErrorSunat{Codigo: "GRE-CREDENCIALES",
			Mensaje: "faltan las credenciales de API de GRE (client_id y client_secret generados en SUNAT Operaciones en Línea)"}
	}

	form := url.Values{
		"grant_type":    {"password"},
		"scope":         {"https://api-cpe.sunat.gob.pe"},
		"client_id":     {c.ClientID},
		"client_secret": {c.ClientSecret},
		"username":      {c.Usuario},
		"password":      {c.Clave},
	}
	destino := strings.TrimRight(c.URLSeguridad, "/") + "/clientessol/" + url.PathEscape(c.ClientID) + "/oauth2/token/"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, destino, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	status, data, err := c.hacer(req)
	if err != nil {
		return "", err
	}
	var r struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
	}
	errJSON := json.Unmarshal(data, &r)
	if status != http.StatusOK || errJSON != nil || r.AccessToken == "" {
		if r.Error != "" {
			// Credenciales inválidas: no se arregla reintentando.
			return "", &ErrorSunat{Codigo: "GRE-TOKEN", Mensaje: strings.TrimSpace(r.Error + " " + r.ErrorDesc)}
		}
		return "", &ErrorHTTP{Status: status, Cuerpo: recortar(data)}
	}
	if r.ExpiresIn <= 0 {
		r.ExpiresIn = 3600
	}
	c.token = r.AccessToken
	// Se renueva un minuto antes para no enviar un token a punto de vencer.
	c.vence = c.reloj().Add(time.Duration(r.ExpiresIn)*time.Second - time.Minute)
	return c.token, nil
}

// EnviarGuia envía el ZIP de la guía (nombre RUC-TIPO-SERIE-NUMERO.zip) y devuelve el ticket.
func (c *ClienteGRE) EnviarGuia(ctx context.Context, nombreZip string, zip []byte) (string, error) {
	suma := sha256.Sum256(zip)
	cuerpo, err := json.Marshal(map[string]any{"archivo": map[string]string{
		"nomArchivo": nombreZip,
		"arcGreZip":  base64.StdEncoding.EncodeToString(zip),
		"hashZip":    hex.EncodeToString(suma[:]),
	}})
	if err != nil {
		return "", err
	}
	nombre := strings.TrimSuffix(nombreZip, ".zip")
	destino := strings.TrimRight(c.URLApi, "/") + "/contribuyente/gem/comprobantes/" + url.PathEscape(nombre)

	status, data, err := c.llamarAPI(ctx, http.MethodPost, destino, cuerpo)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", errorAPI(status, data)
	}
	var r struct {
		NumTicket string `json:"numTicket"`
	}
	if err := json.Unmarshal(data, &r); err != nil || strings.TrimSpace(r.NumTicket) == "" {
		return "", errorAPI(status, data)
	}
	return strings.TrimSpace(r.NumTicket), nil
}

// ConsultarGuia consulta el ticket de una guía. Devuelve Codigo TicketEnProceso
// (98) mientras SUNAT procesa; con 0 o 99 trae el CDR si SUNAT lo generó.
// Si SUNAT rechazó sin CDR, devuelve un *ErrorSunat con el código de error.
func (c *ClienteGRE) ConsultarGuia(ctx context.Context, ticket string) (*EstadoTicket, error) {
	destino := strings.TrimRight(c.URLApi, "/") + "/contribuyente/gem/comprobantes/envios/" + url.PathEscape(ticket)
	status, data, err := c.llamarAPI(ctx, http.MethodGet, destino, nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, errorAPI(status, data)
	}
	var r struct {
		CodRespuesta   string `json:"codRespuesta"`
		ArcCdr         string `json:"arcCdr"`
		IndCdrGenerado string `json:"indCdrGenerado"`
		Error          *struct {
			NumError string `json:"numError"`
			DesError string `json:"desError"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("respuesta de consulta GRE inválida: %s", recortar(data))
	}
	est := &EstadoTicket{Codigo: strings.TrimSpace(r.CodRespuesta)}
	if est.Codigo == TicketEnProceso {
		return est, nil
	}
	if s := strings.TrimSpace(r.ArcCdr); s != "" {
		zip, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, fmt.Errorf("decodificando CDR: %w", err)
		}
		if est.CDR, err = LeerCDR(zip); err != nil {
			return nil, err
		}
		return est, nil
	}
	if r.Error != nil && strings.TrimSpace(r.Error.NumError) != "" {
		return nil, &ErrorSunat{Codigo: strings.TrimSpace(r.Error.NumError), Mensaje: strings.TrimSpace(r.Error.DesError)}
	}
	if est.Codigo == TicketProcesado || est.Codigo == TicketConErrores {
		return nil, fmt.Errorf("ticket con estado %s y sin CDR", est.Codigo)
	}
	return nil, fmt.Errorf("respuesta de consulta GRE inesperada: %s", recortar(data))
}

// llamarAPI agrega el token; si SUNAT responde 401, renueva el token y reintenta una vez.
func (c *ClienteGRE) llamarAPI(ctx context.Context, metodo, destino string, cuerpo []byte) (int, []byte, error) {
	for intento := 0; ; intento++ {
		token, err := c.obtenerToken(ctx, intento > 0)
		if err != nil {
			return 0, nil, err
		}
		var body io.Reader
		if cuerpo != nil {
			body = bytes.NewReader(cuerpo)
		}
		req, err := http.NewRequestWithContext(ctx, metodo, destino, body)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		if cuerpo != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		status, data, err := c.hacer(req)
		if err != nil {
			return 0, nil, err
		}
		if status == http.StatusUnauthorized && intento == 0 {
			continue
		}
		return status, data, nil
	}
}

func (c *ClienteGRE) hacer(req *http.Request) (int, []byte, error) {
	res, err := c.http().Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("conectando con SUNAT (GRE): %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 20<<20))
	if err != nil {
		return 0, nil, err
	}
	return res.StatusCode, data, nil
}

// errorAPI interpreta una respuesta de error de la API GRE. SUNAT responde
// {"cod": "...", "msg": "...", "errors": [{"cod": "...", "msg": "..."}]}; el
// servidor de pruebas agrega "exc" con el detalle.
//
//   - Con un código de 4 dígitos es un error del documento (*ErrorSunat, no se reintenta).
//   - 401, 429 y 5xx sin código son fallas del servicio (*ErrorHTTP, se reintentan).
//   - Otros rechazos con mensaje (400, 422, o 200 sin ticket) son *ErrorSunat con
//     código GRE-RECHAZO: requieren revisión.
func errorAPI(status int, data []byte) error {
	var r struct {
		Cod    any    `json:"cod"`
		Msg    string `json:"msg"`
		Exc    any    `json:"exc"`
		Errors []struct {
			Cod any    `json:"cod"`
			Msg string `json:"msg"`
		} `json:"errors"`
	}
	if json.Unmarshal(data, &r) != nil {
		return &ErrorHTTP{Status: status, Cuerpo: recortar(data)}
	}
	codigo, mensajes := "", []string{}
	if r.Msg != "" {
		mensajes = append(mensajes, r.Msg)
	}
	if exc, ok := r.Exc.(string); ok && strings.Trim(exc, " -") != "" {
		mensajes = append(mensajes, exc)
	}
	candidatos := []string{texto(r.Cod)}
	for _, e := range r.Errors {
		candidatos = append(candidatos, texto(e.Cod))
		if e.Msg != "" {
			mensajes = append(mensajes, e.Msg)
		}
	}
	for _, c := range candidatos {
		if reCodigoSunat.MatchString(c) {
			codigo = c
			break
		}
	}
	mensaje := strings.Join(mensajes, " - ")
	switch {
	case codigo != "":
		return &ErrorSunat{Codigo: codigo, Mensaje: mensaje}
	case status == http.StatusUnauthorized || status == http.StatusTooManyRequests || status >= 500 || mensaje == "":
		return &ErrorHTTP{Status: status, Cuerpo: recortar(data)}
	default:
		return &ErrorSunat{Codigo: "GRE-RECHAZO", Mensaje: mensaje}
	}
}

func texto(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		return fmt.Sprintf("%.0f", x)
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}
