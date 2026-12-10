package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"goett/internal/dominio"
	"goett/internal/pdf"
	"goett/internal/sunat"
	"goett/internal/ubl"
)

// clienteGRE arma el cliente de la API REST de GRE. En beta usa el servidor de
// pruebas de Nubefact con el RUC del emisor; en producción, SUNAT.
func (c config) clienteGRE(ruc string) (*sunat.ClienteGRE, error) {
	if c.beta {
		return sunat.NuevoClienteGREPruebas(ruc), nil
	}
	cli := &sunat.ClienteGRE{
		URLSeguridad: sunat.GRESeguridadProduccion, URLApi: sunat.GREApiProduccion,
		ClientID: os.Getenv("GOETT_GRE_CLIENT_ID"), ClientSecret: os.Getenv("GOETT_GRE_CLIENT_SECRET"),
		Usuario: c.usuario, Clave: c.clave,
	}
	if cli.ClientID == "" || cli.ClientSecret == "" {
		return nil, errors.New("en producción la GRE requiere GOETT_GRE_CLIENT_ID y GOETT_GRE_CLIENT_SECRET " +
			"(se generan en SUNAT Operaciones en Línea > Credenciales de API SUNAT)")
	}
	return cli, nil
}

func cmdGuia(args []string) error {
	fs := flag.NewFlagSet("guia", flag.ExitOnError)
	var o opciones
	o.registrar(fs)
	archivo := fs.String("f", "", "JSON de la guía (obligatorio)")
	numero := fs.Int64("numero", 0, "sobrescribe el número de la guía")
	fs.Parse(args)
	if *archivo == "" {
		return errors.New("falta -f con el JSON de la guía")
	}
	cfg, err := configurar(o.ambiente)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(*archivo)
	if err != nil {
		return err
	}
	var g dominio.Guia
	if err := json.Unmarshal(data, &g); err != nil {
		return fmt.Errorf("%s: JSON inválido: %w", *archivo, err)
	}
	if *numero > 0 {
		g.Numero = *numero
	}
	if err := g.Preparar(time.Now()); err != nil {
		return fmt.Errorf("%s: guía inválida:\n%w", *archivo, err)
	}
	doc, err := ubl.ConstruirGuia(&g)
	if err != nil {
		return err
	}

	nombre := g.NombreArchivo()
	t := g.Traslado
	fmt.Printf("Guía %s  (%s)\n", g.IDDocumento(), nombre)
	if g.Tipo == dominio.TipoGuiaRemitente {
		fmt.Printf("  Motivo:  %s %s  | modalidad %s\n", t.Motivo, t.DescripcionMotivo, t.Modalidad)
	} else {
		fmt.Printf("  Remitente: %s %s\n", g.Remitente.NumDoc, g.Remitente.RazonSocial)
	}
	fmt.Printf("  Destinatario: %s %s\n", g.Destinatario.NumDoc, g.Destinatario.RazonSocial)
	fmt.Printf("  %s -> %s  | inicio %s | peso %s %s\n", g.Partida.Ubigeo, g.Llegada.Ubigeo, t.FechaInicio, t.PesoBruto, t.UnidadPeso)

	zip, hash, err := firmarYGuardar(doc, nombre, cfg, o)
	if err != nil {
		return err
	}
	guardarPDF := func(enlaceQR string) error {
		out, err := pdf.GenerarGuia(&g, hash, enlaceQR, pdf.Opciones{Beta: cfg.beta})
		if err != nil {
			return fmt.Errorf("generando PDF: %w", err)
		}
		ruta := filepath.Join(o.outDir, nombre+".pdf")
		if err := os.WriteFile(ruta, out, 0o644); err != nil {
			return err
		}
		fmt.Printf("  PDF:     %s\n", ruta)
		return nil
	}
	if o.noEnviar {
		return guardarPDF("")
	}
	cli, err := cfg.clienteGRE(g.Emisor.RUC)
	if err != nil {
		return err
	}
	destino := "SUNAT"
	if cfg.beta {
		destino = "servidor de pruebas GRE"
	}
	fmt.Printf("Enviando a %s...\n", destino)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	ticket, err := cli.EnviarGuia(ctx, nombre+".zip", zip)
	if err != nil {
		return errorSunat(err)
	}
	fmt.Printf("  Ticket:  %s\n", ticket)
	cdr, err := esperarGuia(ctx, cli, ticket, nombre, g.Emisor.RUC, o.outDir)
	if cdr != nil && cdr.Aceptado() {
		// El QR de la guía es la URL que SUNAT devuelve en el CDR.
		if errPDF := guardarPDF(cdr.EnlaceQR); errPDF != nil {
			return errPDF
		}
	}
	return err
}

func esperarGuia(ctx context.Context, cli *sunat.ClienteGRE, ticket, nombre, ruc, outDir string) (*sunat.CDR, error) {
	pendiente := fmt.Errorf("sin respuesta definitiva de SUNAT; consulta luego con:\n  goett guia-ticket -t %s -ruc %s -nombre %s", ticket, ruc, nombre)
	for intento := 1; intento <= 10; intento++ {
		est, err := cli.ConsultarGuia(ctx, ticket)
		switch {
		case err != nil && !sunat.EsTransitorio(err):
			return nil, errorSunat(err)
		case err != nil:
			fmt.Printf("  Falla del servicio (%v), reintentando (%d/10)...\n", recortarError(err), intento)
		case est.Codigo == sunat.TicketEnProceso:
			fmt.Printf("  En proceso, reintentando (%d/10)...\n", intento)
		default:
			if err := os.MkdirAll(outDir, 0o755); err != nil {
				return nil, err
			}
			return est.CDR, mostrarCDR(est.CDR, nombre, outDir)
		}
		select {
		case <-ctx.Done():
			return nil, pendiente
		case <-time.After(3 * time.Second):
		}
	}
	return nil, pendiente
}

func cmdGuiaTicket(args []string) error {
	fs := flag.NewFlagSet("guia-ticket", flag.ExitOnError)
	var o opciones
	o.registrar(fs)
	ticket := fs.String("t", "", "ticket devuelto al enviar la guía (obligatorio)")
	ruc := fs.String("ruc", "", "RUC del emisor de la guía (obligatorio)")
	nombre := fs.String("nombre", "", "nombre base para guardar el CDR (por defecto el ticket)")
	fs.Parse(args)
	if *ticket == "" || *ruc == "" {
		return errors.New("faltan -t (ticket) y -ruc")
	}
	if *nombre == "" {
		*nombre = strings.TrimSpace(*ticket)
	}
	cfg, err := configurar(o.ambiente)
	if err != nil {
		return err
	}
	cli, err := cfg.clienteGRE(*ruc)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, err = esperarGuia(ctx, cli, *ticket, *nombre, *ruc, o.outDir)
	return err
}
