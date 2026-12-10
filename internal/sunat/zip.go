package sunat

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/beevik/etree"
)

// Comprimir arma el ZIP que espera SUNAT: un único archivo XML dentro.
func Comprimir(nombreXML string, xml []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(nombreXML)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(xml); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// CDR es la Constancia de Recepción que devuelve SUNAT.
type CDR struct {
	Codigo      string // 0 = aceptado; 2000-3999 rechazado; >= 4000 aceptado con observaciones
	Descripcion string
	Notas       []string // observaciones
	// EnlaceQR: en las guías de remisión, URL de consulta que va en el código QR
	// de la representación impresa (cac:DocumentReference/cbc:DocumentDescription).
	EnlaceQR string
	ZIP      []byte // ZIP original, se debe conservar
	XML      []byte
}

// Aceptado indica si SUNAT aceptó el comprobante (con o sin observaciones).
func (c *CDR) Aceptado() bool {
	n, err := strconv.Atoi(c.Codigo)
	if err != nil {
		return false
	}
	return n == 0 || n >= 4000
}

// LeerCDR extrae y lee el XML ApplicationResponse del ZIP devuelto por SUNAT.
func LeerCDR(data []byte) (*CDR, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("CDR no es un ZIP válido: %w", err)
	}
	var xmlCDR []byte
	for _, f := range zr.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".xml") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		xmlCDR, err = io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, err
		}
		break
	}
	if xmlCDR == nil {
		return nil, fmt.Errorf("el ZIP del CDR no contiene un XML")
	}

	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(xmlCDR); err != nil {
		return nil, fmt.Errorf("leyendo XML del CDR: %w", err)
	}
	cdr := &CDR{ZIP: data, XML: xmlCDR}
	if dr := buscar(doc.Root(), "DocumentResponse"); dr != nil {
		if e := buscar(dr, "ResponseCode"); e != nil {
			cdr.Codigo = strings.TrimSpace(e.Text())
		}
		if e := buscar(dr, "Description"); e != nil {
			cdr.Descripcion = strings.TrimSpace(e.Text())
		}
		if ref := buscar(dr, "DocumentReference"); ref != nil {
			if e := buscar(ref, "DocumentDescription"); e != nil {
				cdr.EnlaceQR = strings.TrimSpace(e.Text())
			}
		}
	}
	var notas []*etree.Element
	buscarTodos(doc.Root(), "Note", &notas)
	for _, n := range notas {
		cdr.Notas = append(cdr.Notas, strings.TrimSpace(n.Text()))
	}
	if cdr.Codigo == "" {
		return nil, fmt.Errorf("el CDR no contiene ResponseCode")
	}
	return cdr, nil
}
