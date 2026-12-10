// Comando goett: emite comprobantes electrónicos a SUNAT desde la terminal.
package main

import (
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/beevik/etree"

	"goett/internal/dominio"
	"goett/internal/firma"
	"goett/internal/pdf"
	"goett/internal/sunat"
	"goett/internal/ubl"
)

func main() {
	if len(os.Args) < 2 {
		uso()
		os.Exit(2)
	}
	cmds := map[string]func([]string) error{
		"cert-prueba": cmdCertPrueba,
		"emitir":      cmdEmitir,
		"resumen":     cmdResumen,
		"baja":        cmdBaja,
		"ticket":      cmdTicket,
		"guia":        cmdGuia,
		"guia-ticket": cmdGuiaTicket,
	}
	cmd, ok := cmds[os.Args[1]]
	if !ok {
		uso()
		os.Exit(2)
	}
	if err := cmd(os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}

func uso() {
	fmt.Fprint(os.Stderr, `goett - facturación electrónica SUNAT

Uso:
  goett cert-prueba [-out certs/prueba.pfx] [-clave 123456]
  goett emitir  -f comprobante.json [-numero N]          factura, boleta, nota de crédito o débito (sendBill)
  goett resumen [-estado 1] [-correlativo N] b1.json ...  resumen diario de boletas y sus notas (sendSummary)
  goett baja    -motivo "texto" [-correlativo N] f1.json ...  comunicación de baja de facturas y sus notas
  goett ticket  -t TICKET [-nombre ARCHIVO]               consulta el resultado de un resumen o baja
  goett guia    -f guia.json [-numero N]                 guía de remisión remitente (09) o transportista (31)
  goett guia-ticket -t TICKET -ruc RUC [-nombre ARCHIVO]  consulta el resultado de una guía

Opciones comunes: -ambiente beta|produccion  -out salida  -sha1  -no-enviar

Variables de entorno (obligatorias en producción, opcionales en beta):
  GOETT_SOL_USUARIO   RUC + usuario secundario SOL (p. ej. 20123456789FACTURA1)
  GOETT_SOL_CLAVE     clave del usuario secundario
  GOETT_CERT          ruta del certificado .pfx      (beta: certs/prueba.pfx)
  GOETT_CERT_CLAVE    contraseña del certificado     (beta: 123456)
  GOETT_GRE_CLIENT_ID, GOETT_GRE_CLIENT_SECRET
                      credenciales de API para la GRE (producción). En beta las guías
                      se envían al servidor de pruebas de Nubefact (SUNAT no tiene uno).
`)
}

// ---------- opciones y configuración comunes ----------

type opciones struct {
	ambiente string
	outDir   string
	sha1     bool
	noEnviar bool
}

func (o *opciones) registrar(fs *flag.FlagSet) {
	fs.StringVar(&o.ambiente, "ambiente", "beta", "beta o produccion")
	fs.StringVar(&o.outDir, "out", "salida", "carpeta donde se guardan XML, ZIP y CDR")
	fs.BoolVar(&o.sha1, "sha1", false, "firmar con RSA-SHA1 en lugar de RSA-SHA256")
	fs.BoolVar(&o.noEnviar, "no-enviar", false, "solo generar y firmar, sin enviar a SUNAT")
}

type config struct {
	beta                bool
	endpoint            string
	usuario, clave      string
	certRuta, certClave string
}

func configurar(ambiente string) (config, error) {
	env := func(k, def string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return def
	}
	switch ambiente {
	case "beta":
		return config{
			beta:      true,
			endpoint:  sunat.EndpointBeta,
			usuario:   env("GOETT_SOL_USUARIO", sunat.BetaRUC+sunat.BetaUsuario),
			clave:     env("GOETT_SOL_CLAVE", sunat.BetaClave),
			certRuta:  env("GOETT_CERT", filepath.Join("certs", "prueba.pfx")),
			certClave: env("GOETT_CERT_CLAVE", "123456"),
		}, nil
	case "produccion":
		cfg := config{
			endpoint:  sunat.EndpointProduccion,
			usuario:   os.Getenv("GOETT_SOL_USUARIO"),
			clave:     os.Getenv("GOETT_SOL_CLAVE"),
			certRuta:  os.Getenv("GOETT_CERT"),
			certClave: os.Getenv("GOETT_CERT_CLAVE"),
		}
		if cfg.usuario == "" || cfg.clave == "" || cfg.certRuta == "" {
			return cfg, errors.New("en producción se requieren GOETT_SOL_USUARIO, GOETT_SOL_CLAVE, GOETT_CERT y GOETT_CERT_CLAVE")
		}
		return cfg, nil
	default:
		return config{}, fmt.Errorf("ambiente %q desconocido (beta o produccion)", ambiente)
	}
}

func (c config) cliente() *sunat.Cliente {
	return &sunat.Cliente{Endpoint: c.endpoint, Usuario: c.usuario, Clave: c.clave}
}

// cargarComprobante lee un JSON, aplica ajustes de Beta y calcula.
func cargarComprobante(ruta string, cfg config, ahora time.Time) (*dominio.Comprobante, error) {
	data, err := os.ReadFile(ruta)
	if err != nil {
		return nil, err
	}
	var c dominio.Comprobante
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: JSON inválido: %w", ruta, err)
	}
	if cfg.beta && c.Emisor.RUC != sunat.BetaRUC {
		fmt.Printf("Aviso: en Beta el emisor debe ser %s; se reemplaza %s.\n", sunat.BetaRUC, c.Emisor.RUC)
		c.Emisor.RUC = sunat.BetaRUC
	}
	if err := c.Calcular(ahora); err != nil {
		return nil, fmt.Errorf("%s: comprobante inválido:\n%w", ruta, err)
	}
	return &c, nil
}

// firmarYGuardar firma el documento y guarda XML y ZIP. Devuelve el ZIP y el hash.
func firmarYGuardar(doc *etree.Document, nombre string, cfg config, o opciones) (zip []byte, hash string, err error) {
	cert, err := firma.CargarPFX(cfg.certRuta, cfg.certClave)
	if err != nil {
		if cfg.beta && errors.Is(err, os.ErrNotExist) {
			return nil, "", fmt.Errorf("%w\nGenera uno con: goett cert-prueba", err)
		}
		return nil, "", err
	}
	f := &firma.Firmador{Cert: cert, Hash: crypto.SHA256, IDFirma: ubl.IDFirma}
	if o.sha1 {
		f.Hash = crypto.SHA1
	}
	if hash, err = f.Firmar(doc); err != nil {
		return nil, "", err
	}
	xml, err := doc.WriteToBytes()
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(o.outDir, 0o755); err != nil {
		return nil, "", err
	}
	rutaXML := filepath.Join(o.outDir, nombre+".xml")
	if err := os.WriteFile(rutaXML, xml, 0o644); err != nil {
		return nil, "", err
	}
	if zip, err = sunat.Comprimir(nombre+".xml", xml); err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(filepath.Join(o.outDir, nombre+".zip"), zip, 0o644); err != nil {
		return nil, "", err
	}
	fmt.Printf("  Hash:    %s\n  XML:     %s\n", hash, rutaXML)
	return zip, hash, nil
}

func mostrarCDR(cdr *sunat.CDR, nombre, outDir string) error {
	rutaCDR := filepath.Join(outDir, "R-"+nombre+".zip")
	if err := os.WriteFile(rutaCDR, cdr.ZIP, 0o644); err != nil {
		return err
	}
	estado := "RECHAZADO"
	switch {
	case cdr.Codigo == "0":
		estado = "ACEPTADO"
	case cdr.Aceptado():
		estado = "ACEPTADO CON OBSERVACIONES"
	}
	fmt.Printf("\n%s\n  Código:  %s\n  Detalle: %s\n", estado, cdr.Codigo, cdr.Descripcion)
	for _, n := range cdr.Notas {
		fmt.Printf("  Obs.:    %s\n", n)
	}
	fmt.Printf("  CDR:     %s\n", rutaCDR)
	if !cdr.Aceptado() {
		return errors.New("rechazado por SUNAT")
	}
	return nil
}

func errorSunat(err error) error {
	var es *sunat.ErrorSunat
	if errors.As(err, &es) {
		return fmt.Errorf("SUNAT rechazó o no procesó el envío\n  Código:  %s\n  Mensaje: %s", es.Codigo, es.Mensaje)
	}
	return err
}

func hoyLima() string {
	return time.Now().In(time.FixedZone("America/Lima", -5*3600)).Format("2006-01-02")
}

// ---------- comandos ----------

func cmdCertPrueba(args []string) error {
	fs := flag.NewFlagSet("cert-prueba", flag.ExitOnError)
	out := fs.String("out", filepath.Join("certs", "prueba.pfx"), "archivo .pfx de salida")
	clave := fs.String("clave", "123456", "contraseña del .pfx")
	ruc := fs.String("ruc", sunat.BetaRUC, "RUC que figura en el certificado")
	fs.Parse(args)

	cert, err := firma.GenerarPrueba(*ruc, "CERTIFICADO DE PRUEBA GOETT")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	if err := cert.GuardarPFX(*out, *clave); err != nil {
		return err
	}
	fmt.Printf("Certificado de prueba creado: %s (contraseña: %s)\n", *out, *clave)
	fmt.Println("Solo sirve para el ambiente Beta de SUNAT.")
	return nil
}

func cmdEmitir(args []string) error {
	fs := flag.NewFlagSet("emitir", flag.ExitOnError)
	var o opciones
	o.registrar(fs)
	archivo := fs.String("f", "", "JSON del comprobante (obligatorio)")
	numero := fs.Int64("numero", 0, "sobrescribe el número del comprobante")
	fs.Parse(args)
	if *archivo == "" {
		return errors.New("falta -f con el JSON del comprobante")
	}
	cfg, err := configurar(o.ambiente)
	if err != nil {
		return err
	}

	c, err := cargarComprobante(*archivo, cfg, time.Now())
	if err != nil {
		return err
	}
	if *numero > 0 {
		if *numero > 99999999 {
			return errors.New("-numero fuera de rango (1 a 99999999)")
		}
		c.Numero = *numero
	}

	doc, err := ubl.Construir(c)
	if err != nil {
		return err
	}
	t := c.Totales
	nombre := c.NombreArchivo()
	fmt.Printf("Comprobante %s  (%s)\n", c.IDDocumento(), nombre)
	if c.EsNota() {
		fmt.Printf("  Modifica: %s  motivo %s: %s\n", c.Nota.DocAfectado, c.Nota.Codigo, c.Nota.Motivo)
	}
	fmt.Printf("  Cliente: %s %s\n", c.Cliente.NumDoc, c.Cliente.RazonSocial)
	if c.TipoOperacion != "" {
		fmt.Printf("  Operación: %s\n", c.TipoOperacion)
	}
	fmt.Printf("  Valor venta %s | IGV %s | Total %s %s\n",
		t.ValorVenta.StringFixed(2), t.IGV.StringFixed(2), t.Total.StringFixed(2), c.Moneda)
	if t.Gratuitas.IsPositive() {
		fmt.Printf("  Gratuitas: %s (IGV referencial %s)\n", t.Gratuitas.StringFixed(2), t.IGVGratuitas.StringFixed(2))
	}
	if t.Descuentos.IsPositive() {
		fmt.Printf("  Descuentos: %s\n", t.Descuentos.StringFixed(2))
	}
	if d := c.Detraccion; d != nil {
		fmt.Printf("  Detracción %s al %s%%: S/ %s  (cuenta %s)\n", d.Codigo, d.Porcentaje, d.Monto.StringFixed(2), d.Cuenta)
	}
	if c.FormaPago.EsCredito() {
		fmt.Printf("  Crédito: pendiente %s en %d cuota(s)\n", t.Pendiente.StringFixed(2), len(c.FormaPago.Cuotas))
	}
	fmt.Printf("  %s\n", dominio.MontoEnLetras(t.Total, c.Moneda))

	zip, hash, err := firmarYGuardar(doc, nombre, cfg, o)
	if err != nil {
		return err
	}
	pdfBytes, err := pdf.Generar(c, hash, pdf.Opciones{Beta: cfg.beta})
	if err != nil {
		return fmt.Errorf("generando PDF: %w", err)
	}
	rutaPDF := filepath.Join(o.outDir, nombre+".pdf")
	if err := os.WriteFile(rutaPDF, pdfBytes, 0o644); err != nil {
		return err
	}
	fmt.Printf("  PDF:     %s\n", rutaPDF)
	if o.noEnviar {
		return nil
	}

	fmt.Printf("Enviando a SUNAT (%s)...\n", o.ambiente)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cdr, err := cfg.cliente().EnviarComprobante(ctx, nombre+".zip", zip)
	if err != nil {
		return errorSunat(err)
	}
	return mostrarCDR(cdr, nombre, o.outDir)
}

func cmdResumen(args []string) error {
	fs := flag.NewFlagSet("resumen", flag.ExitOnError)
	var o opciones
	o.registrar(fs)
	estado := fs.String("estado", dominio.EstadoAdicionar, "1 adicionar, 2 modificar, 3 anular")
	correlativo := fs.Int("correlativo", 1, "correlativo del resumen en el día")
	fs.Parse(args)
	if fs.NArg() == 0 {
		return errors.New("indica los JSON de las boletas o notas a incluir")
	}
	cfg, err := configurar(o.ambiente)
	if err != nil {
		return err
	}

	rs := &dominio.Resumen{Correlativo: *correlativo, FechaGeneracion: hoyLima()}
	for _, ruta := range fs.Args() {
		c, err := cargarComprobante(ruta, cfg, time.Now())
		if err != nil {
			return err
		}
		rs.Lineas = append(rs.Lineas, dominio.LineaResumen{Comprobante: c, Estado: *estado})
	}
	primero := rs.Lineas[0].Comprobante
	rs.Emisor, rs.FechaReferencia = primero.Emisor, primero.FechaEmision
	if err := rs.Validar(); err != nil {
		return fmt.Errorf("resumen inválido:\n%w", err)
	}

	nombre := rs.NombreArchivo()
	fmt.Printf("Resumen diario %s  (%d comprobantes del %s, estado %s)\n", rs.ID(), len(rs.Lineas), rs.FechaReferencia, *estado)
	for _, l := range rs.Lineas {
		fmt.Printf("  %s %s  total %s\n", l.Comprobante.Tipo, l.Comprobante.IDDocumento(), l.Comprobante.Totales.Total.StringFixed(2))
	}
	return enviarAsincrono(ubl.ConstruirResumen(rs), nombre, cfg, o)
}

func cmdBaja(args []string) error {
	fs := flag.NewFlagSet("baja", flag.ExitOnError)
	var o opciones
	o.registrar(fs)
	motivo := fs.String("motivo", "", "motivo de la baja (obligatorio)")
	correlativo := fs.Int("correlativo", 1, "correlativo de la comunicación en el día")
	fs.Parse(args)
	if fs.NArg() == 0 || *motivo == "" {
		return errors.New("indica -motivo y los JSON de los comprobantes a dar de baja")
	}
	cfg, err := configurar(o.ambiente)
	if err != nil {
		return err
	}

	b := &dominio.Baja{Correlativo: *correlativo, FechaGeneracion: hoyLima()}
	for _, ruta := range fs.Args() {
		c, err := cargarComprobante(ruta, cfg, time.Now())
		if err != nil {
			return err
		}
		if b.FechaReferencia == "" {
			b.Emisor, b.FechaReferencia = c.Emisor, c.FechaEmision
		} else if c.FechaEmision != b.FechaReferencia {
			return fmt.Errorf("%s: todos los comprobantes deben tener la misma fecha de emisión", ruta)
		}
		b.Lineas = append(b.Lineas, dominio.LineaBaja{Tipo: c.Tipo, Serie: c.Serie, Numero: c.Numero, Motivo: *motivo})
	}
	if err := b.Validar(); err != nil {
		return fmt.Errorf("comunicación de baja inválida:\n%w", err)
	}

	nombre := b.NombreArchivo()
	fmt.Printf("Comunicación de baja %s  (%d comprobantes del %s)\n", b.ID(), len(b.Lineas), b.FechaReferencia)
	for _, l := range b.Lineas {
		fmt.Printf("  %s %s-%d  motivo: %s\n", l.Tipo, l.Serie, l.Numero, l.Motivo)
	}
	return enviarAsincrono(ubl.ConstruirBaja(b), nombre, cfg, o)
}

func enviarAsincrono(doc *etree.Document, nombre string, cfg config, o opciones) error {
	zip, _, err := firmarYGuardar(doc, nombre, cfg, o)
	if err != nil || o.noEnviar {
		return err
	}
	fmt.Printf("Enviando a SUNAT (%s)...\n", o.ambiente)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cli := cfg.cliente()
	ticket, err := cli.EnviarResumen(ctx, nombre+".zip", zip)
	if err != nil {
		return errorSunat(err)
	}
	fmt.Printf("  Ticket:  %s\n", ticket)
	return esperarTicket(ctx, cli, ticket, nombre, o.outDir)
}

func esperarTicket(ctx context.Context, cli *sunat.Cliente, ticket, nombre, outDir string) error {
	pendiente := fmt.Errorf("sin respuesta definitiva de SUNAT; consulta luego con:\n  goett ticket -t %s -nombre %s", ticket, nombre)
	for intento := 1; intento <= 10; intento++ {
		est, err := cli.ConsultarTicket(ctx, ticket)
		if err != nil {
			if !sunat.EsTransitorio(err) {
				return errorSunat(err)
			}
			fmt.Printf("  Falla del servicio de SUNAT (%v), reintentando (%d/10)...\n", recortarError(err), intento)
		} else if est.Codigo != sunat.TicketEnProceso {
			if est.CDR == nil {
				return fmt.Errorf("ticket con estado %s y sin CDR", est.Codigo)
			}
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return err
			}
			return mostrarCDR(est.CDR, nombre, outDir)
		} else {
			fmt.Printf("  En proceso, reintentando (%d/10)...\n", intento)
		}
		select {
		case <-ctx.Done():
			return pendiente
		case <-time.After(3 * time.Second):
		}
	}
	return pendiente
}

func recortarError(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 90 {
		s = s[:90] + "..."
	}
	return s
}

func cmdTicket(args []string) error {
	fs := flag.NewFlagSet("ticket", flag.ExitOnError)
	var o opciones
	o.registrar(fs)
	ticket := fs.String("t", "", "ticket devuelto por SUNAT (obligatorio)")
	nombre := fs.String("nombre", "", "nombre base para guardar el CDR (por defecto el ticket)")
	fs.Parse(args)
	if *ticket == "" {
		return errors.New("falta -t con el ticket")
	}
	if *nombre == "" {
		*nombre = *ticket
	}
	cfg, err := configurar(o.ambiente)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return esperarTicket(ctx, cfg.cliente(), *ticket, *nombre, o.outDir)
}
