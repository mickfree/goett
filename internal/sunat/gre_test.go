package sunat

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func cdrZip(t *testing.T, codigo string) []byte {
	t.Helper()
	xml := `<ar:ApplicationResponse xmlns:ar="urn:oasis:names:specification:ubl:schema:xsd:ApplicationResponse-2"
		xmlns:cac="urn:oasis:names:specification:ubl:schema:xsd:CommonAggregateComponents-2"
		xmlns:cbc="urn:oasis:names:specification:ubl:schema:xsd:CommonBasicComponents-2">
		<cbc:Note>CDR de prueba</cbc:Note>
		<cac:DocumentResponse>
			<cac:Response><cbc:ResponseCode>` + codigo + `</cbc:ResponseCode><cbc:Description>ACEPTADA</cbc:Description></cac:Response>
			<cac:DocumentReference><cbc:ID>T001-1</cbc:ID><cbc:DocumentDescription>https://qr.test?hashqr=abc</cbc:DocumentDescription></cac:DocumentReference>
		</cac:DocumentResponse></ar:ApplicationResponse>`
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("R-20000000001-09-T001-1.xml")
	w.Write([]byte(xml))
	zw.Close()
	return buf.Bytes()
}

// servidorGRE simula la API de GRE: un solo token vigente por usuario, como SUNAT.
type servidorGRE struct {
	t        *testing.T
	tokens   atomic.Int32
	vigente  atomic.Value
	consulta func(w http.ResponseWriter)
}

func (s *servidorGRE) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/oauth2/token/"):
		r.ParseForm()
		if r.Form.Get("grant_type") != "password" || r.Form.Get("username") != "20000000001MODDATOS" {
			w.WriteHeader(400)
			w.Write([]byte(`{"error":"invalid_grant","error_description":"usuario invalido"}`))
			return
		}
		tok := "tok" + string(rune('0'+s.tokens.Add(1)))
		s.vigente.Store(tok)
		json.NewEncoder(w).Encode(map[string]any{"access_token": tok, "expires_in": 3600})
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+s.vigente.Load().(string) {
		w.WriteHeader(401)
		w.Write([]byte(`{"cod":404,"msg":"Autorización incorrecta. Token NO existe."}`))
		return
	}
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comprobantes/20000000001-09-T001-1"):
		var cuerpo struct {
			Archivo struct{ NomArchivo, ArcGreZip, HashZip string }
		}
		json.NewDecoder(r.Body).Decode(&cuerpo)
		zip, _ := base64.StdEncoding.DecodeString(cuerpo.Archivo.ArcGreZip)
		suma := sha256.Sum256(zip)
		if cuerpo.Archivo.NomArchivo != "20000000001-09-T001-1.zip" || cuerpo.Archivo.HashZip != hex.EncodeToString(suma[:]) {
			w.WriteHeader(422)
			w.Write([]byte(`{"cod":"422","msg":"Validaciones","errors":[{"cod":"1033","msg":"hash incorrecto"}]}`))
			return
		}
		w.Write([]byte(`{"numTicket":"T-1","fecRecepcion":"2026-12-09T10:00:00"}`))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comprobantes/envios/T-1"):
		s.consulta(w)
	default:
		w.WriteHeader(404)
	}
}

func nuevoServidor(t *testing.T, consulta func(w http.ResponseWriter)) (*ClienteGRE, *servidorGRE) {
	s := &servidorGRE{t: t, consulta: consulta}
	s.vigente.Store("")
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	cli := NuevoClienteGREPruebas("20000000001")
	cli.URLSeguridad, cli.URLApi = ts.URL+"/v1", ts.URL+"/v1"
	return cli, s
}

func TestGREEnviarYConsultar(t *testing.T) {
	cdr := cdrZip(t, "0")
	cli, srv := nuevoServidor(t, func(w http.ResponseWriter) {
		json.NewEncoder(w).Encode(map[string]string{"codRespuesta": "0", "indCdrGenerado": "1",
			"arcCdr": base64.StdEncoding.EncodeToString(cdr)})
	})
	ctx := context.Background()
	zip, _ := Comprimir("20000000001-09-T001-1.xml", []byte("<x/>"))
	ticket, err := cli.EnviarGuia(ctx, "20000000001-09-T001-1.zip", zip)
	if err != nil || ticket != "T-1" {
		t.Fatalf("envío: %q %v", ticket, err)
	}
	est, err := cli.ConsultarGuia(ctx, ticket)
	if err != nil {
		t.Fatal(err)
	}
	if est.Codigo != "0" || est.CDR == nil || !est.CDR.Aceptado() || est.CDR.EnlaceQR != "https://qr.test?hashqr=abc" {
		t.Fatalf("estado inesperado: %+v %+v", est, est.CDR)
	}
	if n := srv.tokens.Load(); n != 1 {
		t.Fatalf("se pidieron %d tokens; el token debe reutilizarse", n)
	}
}

func TestGRERenuevaTokenInvalidado(t *testing.T) {
	cli, srv := nuevoServidor(t, func(w http.ResponseWriter) {
		w.Write([]byte(`{"codRespuesta":"98"}`))
	})
	ctx := context.Background()
	if _, err := cli.ConsultarGuia(ctx, "T-1"); err != nil {
		t.Fatal(err)
	}
	srv.vigente.Store("otro") // otro proceso pidió un token y el nuestro dejó de valer
	est, err := cli.ConsultarGuia(ctx, "T-1")
	if err != nil || est.Codigo != TicketEnProceso {
		t.Fatalf("tras renovar: %+v %v", est, err)
	}
	if n := srv.tokens.Load(); n != 2 {
		t.Fatalf("tokens pedidos: %d, se esperaban 2", n)
	}
}

func TestGRERechazoSinCDR(t *testing.T) {
	cli, _ := nuevoServidor(t, func(w http.ResponseWriter) {
		w.Write([]byte(`{"codRespuesta":"99","error":{"numError":"2567","desError":"placa inválida"},"indCdrGenerado":"0"}`))
	})
	_, err := cli.ConsultarGuia(context.Background(), "T-1")
	var es *ErrorSunat
	if !errors.As(err, &es) || es.Codigo != "2567" || EsTransitorio(err) {
		t.Fatalf("se esperaba ErrorSunat 2567 no transitorio, se obtuvo %v", err)
	}
}

func TestGRECredencialesInvalidas(t *testing.T) {
	cli, _ := nuevoServidor(t, nil)
	cli.Usuario = "20000000001OTRO"
	_, err := cli.EnviarGuia(context.Background(), "20000000001-09-T001-1.zip", []byte("x"))
	var es *ErrorSunat
	if !errors.As(err, &es) || es.Codigo != "GRE-TOKEN" || EsTransitorio(err) {
		t.Fatalf("se esperaba GRE-TOKEN no transitorio, se obtuvo %v", err)
	}
}

func TestErrorAPI(t *testing.T) {
	casos := []struct {
		status      int
		cuerpo      string
		codigo      string
		transitorio bool
	}{
		{422, `{"cod":"422","msg":"Validaciones","errors":[{"cod":"1033","msg":"El comprobante fue registrado previamente"}]}`, "1033", false},
		{400, `{"cod":"0151","msg":"El nombre del archivo es inválido"}`, "0151", false},
		{200, `{"cod":"500","msg":"RUC incorrecto, el último dígito debería ser 9"}`, "GRE-RECHAZO", false},
		{500, `{"cod":500,"msg":"Error inesperado","exc":"timeout"}`, "", true},
		{503, `<html>Service Unavailable</html>`, "", true},
	}
	for _, c := range casos {
		err := errorAPI(c.status, []byte(c.cuerpo))
		var es *ErrorSunat
		if c.codigo != "" && (!errors.As(err, &es) || es.Codigo != c.codigo) {
			t.Errorf("%d %s: se esperaba código %s, se obtuvo %v", c.status, c.cuerpo, c.codigo, err)
		}
		if EsTransitorio(err) != c.transitorio {
			t.Errorf("%d %s: transitorio = %v", c.status, c.cuerpo, EsTransitorio(err))
		}
	}
}
