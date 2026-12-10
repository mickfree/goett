// Package servicio contiene los casos de uso: recibir un comprobante, validarlo,
// numerarlo, firmarlo y dejarlo en la cola de envío.
package servicio

import (
	"bytes"
	"context"
	"crypto"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/beevik/etree"

	"goett/internal/almacen"
	"goett/internal/dominio"
	"goett/internal/firma"
	"goett/internal/pdf"
	"goett/internal/sunat"
	"goett/internal/ubl"
)

// ErrValidacion indica que el comprobante recibido tiene datos inválidos.
type ErrValidacion struct{ Err error }

func (e *ErrValidacion) Error() string { return e.Err.Error() }
func (e *ErrValidacion) Unwrap() error { return e.Err }

type Servicio struct {
	Almacen *almacen.Almacen
	Ahora   func() time.Time
}

// Emitir valida, numera, firma y encola un comprobante. Devuelve existente=true
// si la IdempotencyKey ya se había usado (en ese caso no crea nada).
func (s *Servicio) Emitir(ctx context.Context, empresaID string, datos []byte, idempotencyKey string) (*almacen.Registro, bool, error) {
	emp, err := s.Almacen.ObtenerEmpresa(ctx, empresaID)
	if err != nil {
		return nil, false, err
	}
	if !emp.Activa {
		return nil, false, errors.New("la empresa está inactiva")
	}

	var c dominio.Comprobante
	dec := json.NewDecoder(bytes.NewReader(datos))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, false, &ErrValidacion{fmt.Errorf("JSON inválido: %w", err)}
	}

	// El emisor y el número los pone el servicio, nunca el cliente.
	c.Emisor = emp.Emisor
	if emp.Ambiente == "beta" {
		c.Emisor.RUC = sunat.BetaRUC // Beta solo acepta este RUC
	}
	c.Numero = 1 // provisional, para validar; el definitivo se asigna al guardar

	ahora := time.Now()
	if s.Ahora != nil {
		ahora = s.Ahora()
	}
	if err := c.Calcular(ahora); err != nil {
		return nil, false, &ErrValidacion{err}
	}

	cert, err := firma.LeerPFX(emp.CertPFX, emp.CertClave)
	if err != nil {
		return nil, false, fmt.Errorf("certificado de la empresa: %w", err)
	}
	firmador := &firma.Firmador{Cert: cert, Hash: crypto.SHA256, IDFirma: ubl.IDFirma}

	return s.Almacen.CrearComprobante(ctx, almacen.NuevoComprobante{
		EmpresaID:      empresaID,
		IdempotencyKey: idempotencyKey,
		Comprobante:    &c,
		Firmar: func(c *dominio.Comprobante) (*almacen.Firmado, error) {
			doc, err := ubl.Construir(c)
			if err != nil {
				return nil, err
			}
			hash, err := firmador.Firmar(doc)
			if err != nil {
				return nil, err
			}
			xml, err := doc.WriteToBytes()
			if err != nil {
				return nil, err
			}
			return &almacen.Firmado{NombreArchivo: c.NombreArchivo(), Hash: hash, XML: xml}, nil
		},
	})
}

// PDF genera la representación impresa de un comprobante o guía guardado.
func (s *Servicio) PDF(ctx context.Context, empresaID, id string) ([]byte, string, error) {
	reg, err := s.Almacen.ObtenerComprobante(ctx, empresaID, id)
	if err != nil {
		return nil, "", err
	}
	datos, hash, err := s.Almacen.Datos(ctx, empresaID, id)
	if err != nil {
		return nil, "", err
	}
	emp, err := s.Almacen.ObtenerEmpresa(ctx, empresaID)
	if err != nil {
		return nil, "", err
	}
	op := pdf.Opciones{Beta: emp.Ambiente == "beta"}
	if dominio.EsGuia(reg.Tipo) {
		var g dominio.Guia
		if err := json.Unmarshal(datos, &g); err != nil {
			return nil, "", fmt.Errorf("leyendo guía guardada: %w", err)
		}
		// El QR de la guía es la URL que SUNAT devuelve en el CDR.
		enlace := ""
		if reg.TieneCDR {
			zip, _, err := s.Almacen.Archivo(ctx, empresaID, id, "cdr")
			if err != nil {
				return nil, "", err
			}
			if cdr, err := sunat.LeerCDR(zip); err == nil {
				enlace = cdr.EnlaceQR
			}
		}
		out, err := pdf.GenerarGuia(&g, hash, enlace, op)
		return out, g.NombreArchivo(), err
	}
	var c dominio.Comprobante
	if err := json.Unmarshal(datos, &c); err != nil {
		return nil, "", fmt.Errorf("leyendo comprobante guardado: %w", err)
	}
	if err := c.Calcular(time.Now()); err != nil {
		return nil, "", fmt.Errorf("recalculando comprobante guardado: %w", err)
	}
	out, err := pdf.Generar(&c, hash, op)
	return out, c.NombreArchivo(), err
}

// EmitirGuia valida, numera, firma y encola una guía de remisión (09 o 31).
// El envío a SUNAT (API REST de GRE) es asíncrono.
func (s *Servicio) EmitirGuia(ctx context.Context, empresaID string, datos []byte, idempotencyKey string) (*almacen.Registro, bool, error) {
	emp, err := s.Almacen.ObtenerEmpresa(ctx, empresaID)
	if err != nil {
		return nil, false, err
	}
	if !emp.Activa {
		return nil, false, errors.New("la empresa está inactiva")
	}

	var g dominio.Guia
	dec := json.NewDecoder(bytes.NewReader(datos))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&g); err != nil {
		return nil, false, &ErrValidacion{fmt.Errorf("JSON inválido: %w", err)}
	}
	// El emisor y el número los pone el servicio, nunca el cliente.
	g.Emisor = emp.Emisor
	g.Numero = 1 // provisional, para validar; el definitivo se asigna al guardar
	if emp.Ambiente == "beta" {
		// Como en los comprobantes, en Beta se emite con el RUC de pruebas
		// (el servidor de pruebas de GRE valida el dígito verificador).
		g.ReemplazarRUC(sunat.BetaRUC)
	}

	ahora := time.Now()
	if s.Ahora != nil {
		ahora = s.Ahora()
	}
	if err := g.Preparar(ahora); err != nil {
		return nil, false, &ErrValidacion{err}
	}

	cert, err := firma.LeerPFX(emp.CertPFX, emp.CertClave)
	if err != nil {
		return nil, false, fmt.Errorf("certificado de la empresa: %w", err)
	}
	firmador := &firma.Firmador{Cert: cert, Hash: crypto.SHA256, IDFirma: ubl.IDFirma}

	return s.Almacen.CrearGuia(ctx, almacen.NuevaGuia{
		EmpresaID:      empresaID,
		IdempotencyKey: idempotencyKey,
		Guia:           &g,
		Firmar: func(g *dominio.Guia) (*almacen.Firmado, error) {
			doc, err := ubl.ConstruirGuia(g)
			if err != nil {
				return nil, err
			}
			hash, err := firmador.Firmar(doc)
			if err != nil {
				return nil, err
			}
			xml, err := doc.WriteToBytes()
			if err != nil {
				return nil, err
			}
			return &almacen.Firmado{NombreArchivo: g.NombreArchivo(), Hash: hash, XML: xml}, nil
		},
	})
}

// Anular solicita la anulación de un comprobante aceptado. Facturas y sus notas
// (series F) van en una comunicación de baja (RA); boletas y sus notas (series B)
// en un resumen diario con estado 3 (RC). El envío a SUNAT es asíncrono.
func (s *Servicio) Anular(ctx context.Context, empresaID, id, motivo string) (*almacen.Lote, error) {
	motivo = strings.ToUpper(strings.TrimSpace(motivo))
	if motivo == "" || len(motivo) > 100 {
		return nil, &ErrValidacion{errors.New("el motivo es obligatorio (máximo 100 caracteres)")}
	}
	reg, err := s.Almacen.ObtenerComprobante(ctx, empresaID, id)
	if err != nil {
		return nil, err
	}
	if dominio.EsGuia(reg.Tipo) {
		return nil, &almacen.ErrConflicto{Msg: "las guías de remisión no se anulan con comunicación de baja; " +
			"se dan de baja en SUNAT Operaciones en Línea (antes de iniciar el traslado)"}
	}
	emp, err := s.Almacen.ObtenerEmpresa(ctx, empresaID)
	if err != nil {
		return nil, err
	}
	datos, _, err := s.Almacen.Datos(ctx, empresaID, id)
	if err != nil {
		return nil, err
	}
	var c dominio.Comprobante
	if err := json.Unmarshal(datos, &c); err != nil {
		return nil, fmt.Errorf("leyendo comprobante guardado: %w", err)
	}
	if err := c.Calcular(time.Now()); err != nil {
		return nil, fmt.Errorf("recalculando comprobante guardado: %w", err)
	}
	cert, err := firma.LeerPFX(emp.CertPFX, emp.CertClave)
	if err != nil {
		return nil, fmt.Errorf("certificado de la empresa: %w", err)
	}
	firmador := &firma.Firmador{Cert: cert, Hash: crypto.SHA256, IDFirma: ubl.IDFirma}

	ahora := time.Now()
	if s.Ahora != nil {
		ahora = s.Ahora()
	}
	hoy := ahora.In(time.FixedZone("America/Lima", -5*3600)).Format("2006-01-02")
	tipo := "RC"
	if c.Serie[0] == 'F' {
		tipo = "RA"
	}

	return s.Almacen.CrearLote(ctx, almacen.NuevoLote{
		EmpresaID: empresaID, ComprobanteID: id, Motivo: motivo, Tipo: tipo,
		FechaGeneracion: hoy, FechaReferencia: c.FechaEmision,
		Firmar: func(correlativo int) (*almacen.Firmado, error) {
			var doc *etree.Document
			var nombre string
			if tipo == "RA" {
				b := &dominio.Baja{Correlativo: correlativo, FechaGeneracion: hoy, FechaReferencia: c.FechaEmision,
					Emisor: c.Emisor, Lineas: []dominio.LineaBaja{{Tipo: c.Tipo, Serie: c.Serie, Numero: c.Numero, Motivo: motivo}}}
				if err := b.Validar(); err != nil {
					return nil, &ErrValidacion{err}
				}
				doc, nombre = ubl.ConstruirBaja(b), b.NombreArchivo()
			} else {
				rs := &dominio.Resumen{Correlativo: correlativo, FechaGeneracion: hoy, FechaReferencia: c.FechaEmision,
					Emisor: c.Emisor, Lineas: []dominio.LineaResumen{{Comprobante: &c, Estado: dominio.EstadoAnulado}}}
				if err := rs.Validar(); err != nil {
					return nil, &ErrValidacion{err}
				}
				doc, nombre = ubl.ConstruirResumen(rs), rs.NombreArchivo()
			}
			hash, err := firmador.Firmar(doc)
			if err != nil {
				return nil, err
			}
			xml, err := doc.WriteToBytes()
			if err != nil {
				return nil, err
			}
			return &almacen.Firmado{NombreArchivo: nombre, Hash: hash, XML: xml}, nil
		},
	})
}
