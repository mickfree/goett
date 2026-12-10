package despacho

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"goett/internal/almacen"
	"goett/internal/sunat"
)

// ClienteGRE envía guías por la API REST de GRE y consulta sus tickets
// (en producción, *sunat.ClienteGRE).
type ClienteGRE interface {
	EnviarGuia(ctx context.Context, nombreZip string, zip []byte) (string, error)
	ConsultarGuia(ctx context.Context, ticket string) (*sunat.EstadoTicket, error)
}

// ClienteGRESunat crea el cliente de GRE de una empresa: en Beta, el servidor
// de pruebas de Nubefact; en producción, SUNAT con las credenciales de API de la empresa.
func ClienteGRESunat(emp *almacen.Empresa) (ClienteGRE, error) {
	if emp.Ambiente == "beta" {
		// En Beta las guías se emiten con el RUC de pruebas (ver servicio.EmitirGuia).
		return sunat.NuevoClienteGREPruebas(sunat.BetaRUC), nil
	}
	if emp.GREClientID == "" || emp.GREClientSecret == "" {
		return nil, &sunat.ErrorSunat{Codigo: "GRE-CREDENCIALES", Mensaje: "la empresa no tiene credenciales de API GRE; " +
			"configúralas con: goettd empresa-gre -ruc " + emp.Emisor.RUC + " -client-id ... -client-secret ..."}
	}
	return &sunat.ClienteGRE{
		URLSeguridad: sunat.GRESeguridadProduccion, URLApi: sunat.GREApiProduccion,
		ClientID: emp.GREClientID, ClientSecret: emp.GREClientSecret,
		Usuario: emp.SolUsuario, Clave: emp.SolClave,
	}, nil
}

// clientesGRE reutiliza un cliente por empresa y credenciales: SUNAT (y el
// servidor de pruebas) mantienen un solo token vigente por usuario, así que
// pedir uno nuevo en cada envío invalidaría el de otro worker.
type clientesGRE struct {
	mu    sync.Mutex
	cache map[string]ClienteGRE
}

func (c *clientesGRE) obtener(emp *almacen.Empresa, crear func(*almacen.Empresa) (ClienteGRE, error)) (ClienteGRE, error) {
	clave := emp.ID + "|" + emp.Ambiente + "|" + emp.GREClientID + "|" + emp.GREClientSecret + "|" + emp.SolUsuario + "|" + emp.SolClave
	c.mu.Lock()
	defer c.mu.Unlock()
	if cli, ok := c.cache[clave]; ok {
		return cli, nil
	}
	cli, err := crear(emp)
	if err != nil {
		return nil, err
	}
	if c.cache == nil {
		c.cache = map[string]ClienteGRE{}
	}
	c.cache[clave] = cli
	return cli, nil
}

// procesarGuia avanza un paso una guía tomada de la cola: si no tiene ticket la
// envía; si lo tiene, lo consulta hasta obtener el CDR.
func (d *Despachador) procesarGuia(ctx context.Context, t *almacen.Trabajo, emp *almacen.Empresa, log *slog.Logger) error {
	cli, err := d.clientesGRE.obtener(emp, d.NuevoClienteGRE)
	if err != nil {
		return d.manejarError(ctx, t, err, log)
	}
	llamada, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	if t.Ticket == "" {
		zip, err := sunat.Comprimir(t.NombreArchivo+".xml", t.XML)
		if err != nil {
			return err
		}
		ticket, err := cli.EnviarGuia(llamada, t.NombreArchivo+".zip", zip)
		if err != nil {
			return d.manejarError(ctx, t, err, log)
		}
		log.Info("guía recibida por SUNAT", "ticket", ticket)
		return d.Almacen.GuardarTicketGuia(ctx, t.ID, ticket, time.Now().Add(d.EsperaGuia))
	}

	est, err := cli.ConsultarGuia(llamada, t.Ticket)
	if err != nil {
		return d.manejarError(ctx, t, err, log)
	}
	if est.Codigo == sunat.TicketEnProceso || est.CDR == nil {
		if t.Intentos >= d.MaxConsultasTicket {
			return d.Almacen.RegistrarResultado(ctx, t.ID, almacen.Resultado{Estado: almacen.EstadoError,
				Codigo: "TICKET", Descripcion: "SUNAT no terminó de procesar el ticket " + t.Ticket})
		}
		// Espera creciente (5 s, 10 s, 15 s... hasta 1 min) mientras SUNAT procesa.
		espera := d.EsperaGuia * time.Duration(t.Intentos)
		if espera > time.Minute {
			espera = time.Minute
		}
		return d.Almacen.EsperarTicket(ctx, t.ID, time.Now().Add(espera))
	}
	return d.registrarCDR(ctx, t, est.CDR, log)
}
