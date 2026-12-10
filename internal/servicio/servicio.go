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

// PDF genera la representación impresa de un comprobante guardado.
func (s *Servicio) PDF(ctx context.Context, empresaID, id string) ([]byte, string, error) {
	datos, hash, err := s.Almacen.Datos(ctx, empresaID, id)
	if err != nil {
		return nil, "", err
	}
	emp, err := s.Almacen.ObtenerEmpresa(ctx, empresaID)
	if err != nil {
		return nil, "", err
	}
	var c dominio.Comprobante
	if err := json.Unmarshal(datos, &c); err != nil {
		return nil, "", fmt.Errorf("leyendo comprobante guardado: %w", err)
	}
	if err := c.Calcular(time.Now()); err != nil {
		return nil, "", fmt.Errorf("recalculando comprobante guardado: %w", err)
	}
	out, err := pdf.Generar(&c, hash, pdf.Opciones{Beta: emp.Ambiente == "beta"})
	return out, c.NombreArchivo(), err
}

// Anular solicita la anulación de un comprobante aceptado. Facturas y sus notas
// (series F) van en una comunicación de baja (RA); boletas y sus notas (series B)
// en un resumen diario con estado 3 (RC). El envío a SUNAT es asíncrono.
func (s *Servicio) Anular(ctx context.Context, empresaID, id, motivo string) (*almacen.Lote, error) {
	motivo = strings.ToUpper(strings.TrimSpace(motivo))
	if motivo == "" || len(motivo) > 100 {
		return nil, &ErrValidacion{errors.New("el motivo es obligatorio (máximo 100 caracteres)")}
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
