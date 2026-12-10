// Comando goettd: servidor de facturación electrónica (API REST + worker de envío)
// y comandos de administración.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"goett/internal/almacen"
	"goett/internal/api"
	"goett/internal/despacho"
	"goett/internal/dominio"
	"goett/internal/firma"
	"goett/internal/secreto"
	"goett/internal/servicio"
	"goett/internal/sunat"
)

const dbPorDefecto = "postgres://goett:goett@localhost:5439/goett?sslmode=disable"

// cargarEnv lee variables KEY=VALOR de un archivo .env en la carpeta actual,
// sin pisar las que ya estén definidas en el entorno.
func cargarEnv() {
	data, err := os.ReadFile(".env")
	if err != nil {
		return
	}
	for _, linea := range strings.Split(string(data), "\n") {
		linea = strings.TrimSpace(linea)
		if linea == "" || strings.HasPrefix(linea, "#") {
			continue
		}
		k, v, ok := strings.Cut(linea, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"`)
		if _, existe := os.LookupEnv(k); !existe {
			os.Setenv(k, v)
		}
	}
}

func main() {
	cargarEnv()
	if len(os.Args) < 2 {
		uso()
		os.Exit(2)
	}
	cmds := map[string]func([]string) error{
		"servir":         cmdServir,
		"migrar":         cmdMigrar,
		"clave-maestra":  cmdClaveMaestra,
		"empresa-crear":  cmdEmpresaCrear,
		"empresa-listar": cmdEmpresaListar,
		"apikey-crear":   cmdAPIKeyCrear,
		"webhook":        cmdWebhook,
		"empresa-gre":    cmdEmpresaGRE,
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
	fmt.Fprint(os.Stderr, `goettd - servidor de facturación electrónica SUNAT

Uso:
  goettd clave-maestra                       genera una clave maestra para GOETT_CLAVE_MAESTRA
  goettd migrar                              crea o actualiza las tablas
  goettd empresa-crear -ruc ... [opciones]   registra una empresa emisora
  goettd empresa-listar
  goettd apikey-crear -ruc ...               genera una clave de API para la empresa
  goettd webhook -ruc ... -url https://...   configura el webhook de la empresa (-url "" lo desactiva)
  goettd empresa-gre -ruc ... -client-id ... -client-secret ...
                                             credenciales de API para guías de remisión (producción)
  goettd servir [-addr :8080] [-workers 2] [-modo todo|api|worker]

Variables de entorno:
  GOETT_DB_URL          conexión a PostgreSQL (por defecto `+dbPorDefecto+`)
  GOETT_CLAVE_MAESTRA   clave AES-256 en base64 que cifra claves SOL y certificados
`)
}

func abrir(ctx context.Context, conCifrador bool) (*almacen.Almacen, error) {
	url := os.Getenv("GOETT_DB_URL")
	if url == "" {
		url = dbPorDefecto
	}
	var cif *secreto.Cifrador
	if conCifrador {
		var err error
		if cif, err = secreto.Nuevo(os.Getenv("GOETT_CLAVE_MAESTRA")); err != nil {
			return nil, err
		}
	}
	return almacen.Abrir(ctx, url, cif)
}

func cmdClaveMaestra(args []string) error {
	fmt.Println(secreto.NuevaClave())
	fmt.Fprintln(os.Stderr, "Guárdala de forma segura: sin ella no se pueden leer las credenciales guardadas.")
	return nil
}

func cmdMigrar(args []string) error {
	ctx := context.Background()
	a, err := abrir(ctx, false)
	if err != nil {
		return err
	}
	defer a.Cerrar()
	aplicadas, err := a.Migrar(ctx)
	if err != nil {
		return err
	}
	if len(aplicadas) == 0 {
		fmt.Println("La base de datos ya está al día.")
	}
	for _, v := range aplicadas {
		fmt.Println("Aplicada:", v)
	}
	return nil
}

func cmdEmpresaCrear(args []string) error {
	fs := flag.NewFlagSet("empresa-crear", flag.ExitOnError)
	var e dominio.Emisor
	fs.StringVar(&e.RUC, "ruc", "", "RUC (obligatorio)")
	fs.StringVar(&e.RazonSocial, "razon-social", "", "razón social (obligatorio)")
	fs.StringVar(&e.NombreComercial, "nombre-comercial", "", "nombre comercial")
	fs.StringVar(&e.Direccion.Ubigeo, "ubigeo", "", "ubigeo del domicilio fiscal (6 dígitos)")
	fs.StringVar(&e.Direccion.Departamento, "departamento", "", "")
	fs.StringVar(&e.Direccion.Provincia, "provincia", "", "")
	fs.StringVar(&e.Direccion.Distrito, "distrito", "", "")
	fs.StringVar(&e.Direccion.Urbanizacion, "urbanizacion", "", "")
	fs.StringVar(&e.Direccion.Direccion, "direccion", "", "dirección")
	fs.StringVar(&e.Direccion.CodLocal, "cod-local", "0000", "código de establecimiento anexo")
	ambiente := fs.String("ambiente", "beta", "beta o produccion")
	solUsuario := fs.String("sol-usuario", "", "RUC + usuario secundario SOL (beta: credenciales públicas)")
	solClave := fs.String("sol-clave", "", "clave del usuario secundario SOL")
	certRuta := fs.String("cert", "", "certificado .pfx (beta: se genera uno de prueba)")
	certClave := fs.String("cert-clave", "", "contraseña del certificado")
	greID := fs.String("gre-client-id", "", "client_id de la API de GRE (producción; opcional)")
	greSecreto := fs.String("gre-client-secret", "", "client_secret de la API de GRE")
	fs.Parse(args)

	if e.RUC == "" || e.RazonSocial == "" {
		return errors.New("-ruc y -razon-social son obligatorios")
	}
	if (*greID == "") != (*greSecreto == "") {
		return errors.New("-gre-client-id y -gre-client-secret van juntos")
	}
	n := almacen.EmpresaNueva{Emisor: e, Ambiente: *ambiente, SolUsuario: *solUsuario, SolClave: *solClave, CertClave: *certClave,
		GREClientID: *greID, GREClientSecret: *greSecreto}
	switch *ambiente {
	case "beta":
		if n.SolUsuario == "" {
			n.SolUsuario, n.SolClave = sunat.BetaRUC+sunat.BetaUsuario, sunat.BetaClave
		}
		if *certRuta == "" {
			cert, err := firma.GenerarPrueba(e.RUC, e.RazonSocial)
			if err != nil {
				return err
			}
			n.CertClave = "prueba"
			if n.CertPFX, err = cert.PFX(n.CertClave); err != nil {
				return err
			}
			fmt.Println("Se generó un certificado de prueba (solo válido en Beta).")
		}
	case "produccion":
		if n.SolUsuario == "" || n.SolClave == "" || *certRuta == "" {
			return errors.New("en producción se requieren -sol-usuario, -sol-clave, -cert y -cert-clave")
		}
	default:
		return fmt.Errorf("ambiente %q inválido", *ambiente)
	}
	if *certRuta != "" {
		data, err := os.ReadFile(*certRuta)
		if err != nil {
			return err
		}
		cert, err := firma.LeerPFX(data, n.CertClave)
		if err != nil {
			return fmt.Errorf("el certificado no se pudo abrir: %w", err)
		}
		if time.Now().After(cert.Cert.NotAfter) {
			return fmt.Errorf("el certificado venció el %s", cert.Cert.NotAfter.Format("2006-01-02"))
		}
		n.CertPFX = data
	}

	ctx := context.Background()
	a, err := abrir(ctx, true)
	if err != nil {
		return err
	}
	defer a.Cerrar()
	id, err := a.CrearEmpresa(ctx, n)
	if err != nil {
		return err
	}
	fmt.Printf("Empresa creada: %s  %s  (%s)\nID: %s\n", e.RUC, e.RazonSocial, *ambiente, id)
	fmt.Printf("Siguiente paso: goettd apikey-crear -ruc %s\n", e.RUC)
	return nil
}

func cmdEmpresaListar(args []string) error {
	ctx := context.Background()
	a, err := abrir(ctx, false)
	if err != nil {
		return err
	}
	defer a.Cerrar()
	es, err := a.ListarEmpresas(ctx)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUC\tRAZÓN SOCIAL\tAMBIENTE\tACTIVA\tCOMPROBANTES\tID")
	for _, e := range es {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%d\t%s\n", e.RUC, e.RazonSocial, e.Ambiente, e.Activa, e.Comprobantes, e.ID)
	}
	return tw.Flush()
}

func cmdAPIKeyCrear(args []string) error {
	fs := flag.NewFlagSet("apikey-crear", flag.ExitOnError)
	ruc := fs.String("ruc", "", "RUC de la empresa (obligatorio)")
	desc := fs.String("descripcion", "", "para qué sistema es la clave (p. ej. ERP ventas)")
	fs.Parse(args)
	if *ruc == "" {
		return errors.New("-ruc es obligatorio")
	}
	ctx := context.Background()
	a, err := abrir(ctx, true)
	if err != nil {
		return err
	}
	defer a.Cerrar()
	emp, err := a.EmpresaPorRUC(ctx, *ruc)
	if errors.Is(err, almacen.ErrNoEncontrado) {
		return fmt.Errorf("no existe una empresa con RUC %s", *ruc)
	}
	if err != nil {
		return err
	}
	clave, err := a.CrearAPIKey(ctx, emp.ID, *desc)
	if err != nil {
		return err
	}
	fmt.Println(clave)
	fmt.Fprintln(os.Stderr, "Copia la clave ahora: no se volverá a mostrar (solo se guarda su hash).")
	return nil
}

func cmdWebhook(args []string) error {
	fs := flag.NewFlagSet("webhook", flag.ExitOnError)
	ruc := fs.String("ruc", "", "RUC de la empresa (obligatorio)")
	destino := fs.String("url", "", "URL que recibirá las notificaciones (vacía = desactivar)")
	fs.Parse(args)
	if *ruc == "" {
		return errors.New("-ruc es obligatorio")
	}
	ctx := context.Background()
	a, err := abrir(ctx, true)
	if err != nil {
		return err
	}
	defer a.Cerrar()
	emp, err := a.EmpresaPorRUC(ctx, *ruc)
	if errors.Is(err, almacen.ErrNoEncontrado) {
		return fmt.Errorf("no existe una empresa con RUC %s", *ruc)
	}
	if err != nil {
		return err
	}
	secreto, err := a.ConfigurarWebhook(ctx, emp.ID, *destino)
	if err != nil {
		return err
	}
	if *destino == "" {
		fmt.Println("Webhook desactivado.")
		return nil
	}
	fmt.Println(secreto)
	fmt.Fprintln(os.Stderr, "Secreto para verificar la firma X-Goett-Firma. Cópialo ahora: no se volverá a mostrar.")
	return nil
}

func cmdEmpresaGRE(args []string) error {
	fs := flag.NewFlagSet("empresa-gre", flag.ExitOnError)
	ruc := fs.String("ruc", "", "RUC de la empresa (obligatorio)")
	id := fs.String("client-id", "", "client_id (vacío = borrar las credenciales)")
	secreto := fs.String("client-secret", "", "client_secret")
	fs.Parse(args)
	if *ruc == "" {
		return errors.New("-ruc es obligatorio")
	}
	ctx := context.Background()
	a, err := abrir(ctx, true)
	if err != nil {
		return err
	}
	defer a.Cerrar()
	emp, err := a.EmpresaPorRUC(ctx, *ruc)
	if errors.Is(err, almacen.ErrNoEncontrado) {
		return fmt.Errorf("no existe una empresa con RUC %s", *ruc)
	}
	if err != nil {
		return err
	}
	if err := a.ConfigurarGRE(ctx, emp.ID, *id, *secreto); err != nil {
		return err
	}
	switch {
	case *id == "":
		fmt.Println("Credenciales de GRE eliminadas.")
	case emp.Ambiente == "beta":
		fmt.Println("Credenciales de GRE guardadas. En beta no se usan: las guías van al servidor de pruebas de Nubefact.")
	default:
		fmt.Println("Credenciales de GRE guardadas.")
	}
	return nil
}

func cmdServir(args []string) error {
	fs := flag.NewFlagSet("servir", flag.ExitOnError)
	addr := fs.String("addr", ":8080", "dirección HTTP")
	workers := fs.Int("workers", 2, "workers de envío a SUNAT")
	modo := fs.String("modo", "todo", "todo, api o worker")
	fs.Parse(args)
	if *modo != "todo" && *modo != "api" && *modo != "worker" {
		return fmt.Errorf("modo %q inválido", *modo)
	}

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a, err := abrir(ctx, true)
	if err != nil {
		return err
	}
	defer a.Cerrar()
	if aplicadas, err := a.Migrar(ctx); err != nil {
		return err
	} else if len(aplicadas) > 0 {
		log.Info("migraciones aplicadas", "versiones", strings.Join(aplicadas, ", "))
	}

	terminado := make(chan struct{})
	if *modo != "api" {
		d := &despacho.Despachador{Almacen: a, Workers: *workers, Log: log}
		go func() {
			d.Ejecutar(ctx)
			close(terminado)
		}()
		log.Info("worker iniciado", "workers", *workers)
	} else {
		close(terminado)
	}

	if *modo == "worker" {
		<-ctx.Done()
	} else {
		srv := &http.Server{
			Addr:              *addr,
			Handler:           (&api.API{Servicio: &servicio.Servicio{Almacen: a}, Almacen: a, Log: log}).Handler(),
			ReadHeaderTimeout: 10 * time.Second,
		}
		errSrv := make(chan error, 1)
		go func() { errSrv <- srv.ListenAndServe() }()
		log.Info("API escuchando", "addr", *addr)
		select {
		case err := <-errSrv:
			return err
		case <-ctx.Done():
		}
		apagar, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		srv.Shutdown(apagar)
	}
	log.Info("cerrando: esperando que terminen los envíos en curso")
	<-terminado
	return nil
}
