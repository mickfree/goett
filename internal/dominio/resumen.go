package dominio

import (
	"errors"
	"fmt"
	"strings"
)

// Estados de un comprobante en el resumen diario.
const (
	EstadoAdicionar = "1"
	EstadoModificar = "2"
	EstadoAnulado   = "3"
)

// Resumen es el resumen diario (RC) de boletas y sus notas.
type Resumen struct {
	Correlativo     int
	FechaGeneracion string // YYYY-MM-DD
	FechaReferencia string // fecha de emisión de los comprobantes
	Emisor          Emisor
	Lineas          []LineaResumen
}

type LineaResumen struct {
	Comprobante *Comprobante // ya calculado
	Estado      string
}

func (r *Resumen) ID() string {
	return fmt.Sprintf("RC-%s-%d", strings.ReplaceAll(r.FechaGeneracion, "-", ""), r.Correlativo)
}

func (r *Resumen) NombreArchivo() string { return r.Emisor.RUC + "-" + r.ID() }

func (r *Resumen) Validar() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if r.Correlativo < 1 {
		add("correlativo inválido")
	}
	if !reFecha.MatchString(r.FechaGeneracion) || !reFecha.MatchString(r.FechaReferencia) {
		add("fechas inválidas")
	}
	if r.FechaGeneracion < r.FechaReferencia {
		add("la fecha de generación no puede ser anterior a la de emisión de los comprobantes")
	}
	if len(r.Lineas) == 0 || len(r.Lineas) > 500 {
		add("el resumen debe tener entre 1 y 500 comprobantes")
	}
	for i, l := range r.Lineas {
		c := l.Comprobante
		n := i + 1
		if c.Serie == "" || c.Serie[0] != 'B' {
			add("línea %d (%s): el resumen diario solo admite boletas y sus notas (series B)", n, c.IDDocumento())
		}
		if c.FechaEmision != r.FechaReferencia {
			add("línea %d (%s): fecha de emisión %s distinta a la del resumen %s", n, c.IDDocumento(), c.FechaEmision, r.FechaReferencia)
		}
		if c.Emisor.RUC != r.Emisor.RUC {
			add("línea %d (%s): emisor distinto", n, c.IDDocumento())
		}
		switch l.Estado {
		case EstadoAdicionar, EstadoModificar, EstadoAnulado:
		default:
			add("línea %d: estado %q inválido (1 adicionar, 2 modificar, 3 anular)", n, l.Estado)
		}
	}
	return errors.Join(errs...)
}

// Baja es la comunicación de baja (RA) de facturas y sus notas.
type Baja struct {
	Correlativo     int
	FechaGeneracion string
	FechaReferencia string // fecha de emisión de los comprobantes
	Emisor          Emisor
	Lineas          []LineaBaja
}

type LineaBaja struct {
	Tipo   string
	Serie  string
	Numero int64
	Motivo string
}

func (b *Baja) ID() string {
	return fmt.Sprintf("RA-%s-%d", strings.ReplaceAll(b.FechaGeneracion, "-", ""), b.Correlativo)
}

func (b *Baja) NombreArchivo() string { return b.Emisor.RUC + "-" + b.ID() }

func (b *Baja) Validar() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if b.Correlativo < 1 {
		add("correlativo inválido")
	}
	if !reFecha.MatchString(b.FechaGeneracion) || !reFecha.MatchString(b.FechaReferencia) {
		add("fechas inválidas")
	}
	if len(b.Lineas) == 0 {
		add("la comunicación de baja no tiene comprobantes")
	}
	for i, l := range b.Lineas {
		n := i + 1
		switch l.Tipo {
		case TipoFactura, TipoNotaCredito, TipoNotaDebito:
		default:
			add("línea %d: tipo %s no se da de baja por RA (las boletas se anulan en el resumen diario con estado 3)", n, l.Tipo)
		}
		if l.Serie == "" || l.Serie[0] != 'F' {
			add("línea %d: serie %q inválida para comunicación de baja", n, l.Serie)
		}
		if strings.TrimSpace(l.Motivo) == "" {
			add("línea %d: falta el motivo de baja", n)
		}
	}
	return errors.Join(errs...)
}
