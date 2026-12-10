// Package despacho contiene el worker que toma comprobantes de la cola y los
// envía a SUNAT, con reintentos ante fallas del servicio.
package despacho

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"goett/internal/almacen"
	"goett/internal/dominio"
	"goett/internal/sunat"
)

// Enviador envía un comprobante a SUNAT (en producción, *sunat.Cliente).
type Enviador interface {
	EnviarComprobante(ctx context.Context, nombreZip string, zip []byte) (*sunat.CDR, error)
}

type Despachador struct {
	Almacen *almacen.Almacen
	// NuevoEnviador crea el cliente SUNAT para una empresa. Por defecto, sunat.Cliente.
	NuevoEnviador func(emp *almacen.Empresa) Enviador
	// NuevoClienteResumen crea el cliente para RA/RC. Por defecto, sunat.Cliente.
	NuevoClienteResumen func(emp *almacen.Empresa) ClienteResumen
	// NuevoClienteGRE crea el cliente de la API GRE para una empresa. Por defecto, ClienteGRESunat.
	NuevoClienteGRE    func(emp *almacen.Empresa) (ClienteGRE, error)
	EsperaGuia         time.Duration // espera entre consultas del ticket de una guía
	Workers            int
	Intervalo          time.Duration // espera cuando la cola está vacía
	MaxIntentos        int
	EsperaTicket       time.Duration // espera entre consultas de un ticket
	MaxConsultasTicket int
	MaxIntentosWebhook int
	HTTP               *http.Client // para webhooks
	Log                *slog.Logger

	clientesGRE clientesGRE
}

func clienteSunat(emp *almacen.Empresa) *sunat.Cliente {
	endpoint := sunat.EndpointProduccion
	if emp.Ambiente == "beta" {
		endpoint = sunat.EndpointBeta
	}
	return &sunat.Cliente{Endpoint: endpoint, Usuario: emp.SolUsuario, Clave: emp.SolClave}
}

func EnviadorSunat(emp *almacen.Empresa) Enviador { return clienteSunat(emp) }

func (d *Despachador) defaults() {
	if d.NuevoEnviador == nil {
		d.NuevoEnviador = EnviadorSunat
	}
	if d.Workers <= 0 {
		d.Workers = 2
	}
	if d.Intervalo <= 0 {
		d.Intervalo = time.Second
	}
	if d.MaxIntentos <= 0 {
		d.MaxIntentos = 10
	}
	if d.NuevoClienteResumen == nil {
		d.NuevoClienteResumen = ClienteResumenSunat
	}
	if d.NuevoClienteGRE == nil {
		d.NuevoClienteGRE = ClienteGRESunat
	}
	if d.EsperaGuia <= 0 {
		d.EsperaGuia = 5 * time.Second
	}
	if d.EsperaTicket <= 0 {
		d.EsperaTicket = 10 * time.Second
	}
	if d.MaxConsultasTicket <= 0 {
		d.MaxConsultasTicket = 60
	}
	if d.MaxIntentosWebhook <= 0 {
		d.MaxIntentosWebhook = 12
	}
	if d.HTTP == nil {
		d.HTTP = &http.Client{Timeout: 15 * time.Second}
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
}

// Ejecutar procesa la cola hasta que ctx se cancele.
func (d *Despachador) Ejecutar(ctx context.Context) {
	d.defaults()
	var wg sync.WaitGroup

	// Recupera envíos que quedaron a medias (proceso caído, corte de red...).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			if n, err := d.Almacen.RecuperarColgados(ctx, 5*time.Minute); err != nil && ctx.Err() == nil {
				d.Log.Error("recuperando envíos colgados", "error", err)
			} else if n > 0 {
				d.Log.Warn("envíos colgados devueltos a la cola", "cantidad", n)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()

	ciclo := func(nombre string, paso func(context.Context) (bool, error)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				hubo, err := paso(ctx)
				if err != nil && ctx.Err() == nil {
					d.Log.Error("procesando "+nombre, "error", err)
				}
				if !hubo || err != nil {
					select {
					case <-ctx.Done():
					case <-time.After(d.Intervalo):
					}
				}
			}
		}()
	}
	for i := 0; i < d.Workers; i++ {
		ciclo("comprobantes", d.ProcesarUno)
	}
	ciclo("anulaciones", d.ProcesarLote)
	ciclo("webhooks", d.EntregarEvento)
	wg.Wait()
}

// ProcesarUno toma un comprobante de la cola y lo envía. Devuelve false si la cola estaba vacía.
func (d *Despachador) ProcesarUno(ctx context.Context) (bool, error) {
	d.defaults()
	t, err := d.Almacen.TomarTrabajo(ctx)
	if err != nil || t == nil {
		return false, err
	}
	// A partir de aquí el comprobante está reservado: usar un contexto propio para
	// registrar el resultado aunque el proceso se esté cerrando.
	bg := context.WithoutCancel(ctx)
	log := d.Log.With("comprobante", t.Documento, "id", t.ID, "intento", t.Intentos)

	emp, err := d.Almacen.ObtenerEmpresa(bg, t.EmpresaID)
	if err != nil {
		return true, d.reprogramar(bg, t, "leyendo empresa: "+err.Error(), log)
	}
	if dominio.EsGuia(t.Tipo) {
		return true, d.procesarGuia(bg, t, emp, log)
	}
	zip, err := sunat.Comprimir(t.NombreArchivo+".xml", t.XML)
	if err != nil {
		return true, err
	}

	envCtx, cancel := context.WithTimeout(bg, 90*time.Second)
	defer cancel()
	cdr, err := d.NuevoEnviador(emp).EnviarComprobante(envCtx, t.NombreArchivo+".zip", zip)
	if err != nil {
		return true, d.manejarError(bg, t, err, log)
	}
	return true, d.registrarCDR(bg, t, cdr, log)
}

func (d *Despachador) registrarCDR(ctx context.Context, t *almacen.Trabajo, cdr *sunat.CDR, log *slog.Logger) error {
	estado := almacen.EstadoRechazado
	switch {
	case cdr.Codigo == "0":
		estado = almacen.EstadoAceptado
	case cdr.Aceptado():
		estado = almacen.EstadoObservado
	}
	log.Info("respuesta de SUNAT", "estado", estado, "codigo", cdr.Codigo, "descripcion", cdr.Descripcion)
	return d.Almacen.RegistrarResultado(ctx, t.ID, almacen.Resultado{
		Estado: estado, Codigo: cdr.Codigo, Descripcion: cdr.Descripcion, Notas: cdr.Notas, CDR: cdr.ZIP,
	})
}

func (d *Despachador) manejarError(ctx context.Context, t *almacen.Trabajo, err error, log *slog.Logger) error {
	var es *sunat.ErrorSunat
	if errors.As(err, &es) && !sunat.EsTransitorio(err) {
		// Código de validación de SUNAT: 2000-3999 es rechazo del comprobante;
		// 0100-1999 son excepciones (credenciales, formato, duplicado...) que requieren revisión.
		estado := almacen.EstadoError
		if n, _ := strconv.Atoi(es.Codigo); n >= 2000 && n < 4000 {
			estado = almacen.EstadoRechazado
		}
		log.Warn("SUNAT no aceptó el comprobante", "estado", estado, "codigo", es.Codigo, "mensaje", es.Mensaje)
		return d.Almacen.RegistrarResultado(ctx, t.ID, almacen.Resultado{
			Estado: estado, Codigo: es.Codigo, Descripcion: es.Mensaje,
		})
	}
	return d.reprogramar(ctx, t, err.Error(), log)
}

// reprogramar devuelve el comprobante a la cola con espera exponencial
// (30 s, 1 min, 2 min... hasta 30 min), o lo marca en error al agotar intentos.
func (d *Despachador) reprogramar(ctx context.Context, t *almacen.Trabajo, motivo string, log *slog.Logger) error {
	if t.Intentos >= d.MaxIntentos {
		log.Error("intentos agotados", "motivo", motivo)
		return d.Almacen.RegistrarResultado(ctx, t.ID, almacen.Resultado{
			Estado: almacen.EstadoError, Codigo: "REINTENTOS", Descripcion: "intentos agotados: " + motivo,
		})
	}
	espera := backoff(t.Intentos)
	log.Warn("falla transitoria, se reintentará", "motivo", motivo, "en", espera)
	return d.Almacen.Reprogramar(ctx, t.ID, motivo, time.Now().Add(espera))
}
