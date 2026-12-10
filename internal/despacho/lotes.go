package despacho

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"goett/internal/almacen"
	"goett/internal/sunat"
)

// ClienteResumen envía resúmenes y bajas y consulta sus tickets (en producción, *sunat.Cliente).
type ClienteResumen interface {
	EnviarResumen(ctx context.Context, nombreZip string, zip []byte) (string, error)
	ConsultarTicket(ctx context.Context, ticket string) (*sunat.EstadoTicket, error)
}

func ClienteResumenSunat(emp *almacen.Empresa) ClienteResumen { return clienteSunat(emp) }

// ProcesarLote toma un lote (RA o RC) y avanza un paso: si no tiene ticket lo
// envía con sendSummary; si lo tiene, consulta getStatus. Devuelve false si no había.
func (d *Despachador) ProcesarLote(ctx context.Context) (bool, error) {
	d.defaults()
	t, err := d.Almacen.TomarLote(ctx)
	if err != nil || t == nil {
		return false, err
	}
	bg := context.WithoutCancel(ctx)
	log := d.Log.With("lote", t.Identificador, "id", t.ID, "intento", t.Intentos)

	emp, err := d.Almacen.ObtenerEmpresa(bg, t.EmpresaID)
	if err != nil {
		return true, d.reprogramarLote(bg, t, "leyendo empresa: "+err.Error(), log)
	}
	cli := d.NuevoClienteResumen(emp)
	llamada, cancel := context.WithTimeout(bg, 90*time.Second)
	defer cancel()

	if t.Ticket == "" {
		zip, err := sunat.Comprimir(t.NombreArchivo+".xml", t.XML)
		if err != nil {
			return true, err
		}
		ticket, err := cli.EnviarResumen(llamada, t.NombreArchivo+".zip", zip)
		if err != nil {
			return true, d.errorLote(bg, t, err, log)
		}
		log.Info("lote recibido por SUNAT", "ticket", ticket)
		return true, d.Almacen.GuardarTicket(bg, t.ID, ticket, time.Now().Add(d.EsperaTicket))
	}

	est, err := cli.ConsultarTicket(llamada, t.Ticket)
	if err != nil {
		return true, d.errorLote(bg, t, err, log)
	}
	if est.Codigo == sunat.TicketEnProceso || est.CDR == nil {
		if t.Intentos >= d.MaxConsultasTicket {
			return true, d.Almacen.FinalizarLote(bg, t.ID, almacen.Resultado{Estado: almacen.LoteError,
				Codigo: "TICKET", Descripcion: "SUNAT no terminó de procesar el ticket " + t.Ticket})
		}
		return true, d.Almacen.ReprogramarLote(bg, t.ID, "", time.Now().Add(d.EsperaTicket))
	}
	estado := almacen.LoteRechazado
	if est.CDR.Aceptado() {
		estado = almacen.LoteAceptado
	}
	log.Info("respuesta de SUNAT", "estado", estado, "codigo", est.CDR.Codigo, "descripcion", est.CDR.Descripcion)
	return true, d.Almacen.FinalizarLote(bg, t.ID, almacen.Resultado{Estado: estado, Codigo: est.CDR.Codigo,
		Descripcion: est.CDR.Descripcion, Notas: est.CDR.Notas, CDR: est.CDR.ZIP})
}

func (d *Despachador) errorLote(ctx context.Context, t *almacen.TrabajoLote, err error, log *slog.Logger) error {
	var es *sunat.ErrorSunat
	if errors.As(err, &es) && !sunat.EsTransitorio(err) {
		log.Warn("SUNAT no aceptó el lote", "codigo", es.Codigo, "mensaje", es.Mensaje)
		return d.Almacen.FinalizarLote(ctx, t.ID, almacen.Resultado{Estado: almacen.LoteRechazado,
			Codigo: es.Codigo, Descripcion: es.Mensaje})
	}
	return d.reprogramarLote(ctx, t, err.Error(), log)
}

func (d *Despachador) reprogramarLote(ctx context.Context, t *almacen.TrabajoLote, motivo string, log *slog.Logger) error {
	if t.Intentos >= d.MaxIntentos {
		log.Error("intentos agotados", "motivo", motivo)
		return d.Almacen.FinalizarLote(ctx, t.ID, almacen.Resultado{Estado: almacen.LoteError,
			Codigo: "REINTENTOS", Descripcion: "intentos agotados: " + motivo})
	}
	espera := backoff(t.Intentos)
	log.Warn("falla transitoria en lote, se reintentará", "motivo", motivo, "en", espera)
	return d.Almacen.ReprogramarLote(ctx, t.ID, motivo, time.Now().Add(espera))
}

// backoff: 30 s, 1 min, 2 min... hasta 30 min.
func backoff(intento int) time.Duration {
	if intento < 1 {
		intento = 1
	}
	espera := 30 * time.Second << (intento - 1)
	if espera > 30*time.Minute || espera <= 0 {
		espera = 30 * time.Minute
	}
	return espera
}
