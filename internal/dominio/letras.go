package dominio

import (
	"fmt"
	"strings"

	"github.com/shopspring/decimal"
)

var (
	unidades = []string{"", "UNO", "DOS", "TRES", "CUATRO", "CINCO", "SEIS", "SIETE", "OCHO", "NUEVE",
		"DIEZ", "ONCE", "DOCE", "TRECE", "CATORCE", "QUINCE", "DIECISEIS", "DIECISIETE", "DIECIOCHO", "DIECINUEVE",
		"VEINTE", "VEINTIUNO", "VEINTIDOS", "VEINTITRES", "VEINTICUATRO", "VEINTICINCO", "VEINTISEIS",
		"VEINTISIETE", "VEINTIOCHO", "VEINTINUEVE"}
	decenas  = []string{"", "", "", "TREINTA", "CUARENTA", "CINCUENTA", "SESENTA", "SETENTA", "OCHENTA", "NOVENTA"}
	centenas = []string{"", "CIENTO", "DOSCIENTOS", "TRESCIENTOS", "CUATROCIENTOS", "QUINIENTOS",
		"SEISCIENTOS", "SETECIENTOS", "OCHOCIENTOS", "NOVECIENTOS"}
)

var nombresMoneda = map[string]string{
	"PEN": "SOLES",
	"USD": "DOLARES AMERICANOS",
}

// MontoEnLetras devuelve la leyenda 1000 de SUNAT, p. ej.
// "SON CIENTO DIECIOCHO CON 00/100 SOLES".
func MontoEnLetras(monto decimal.Decimal, moneda string) string {
	monto = monto.Round(2)
	entero := monto.IntPart()
	centimos := monto.Sub(decimal.NewFromInt(entero)).Shift(2).IntPart()
	nombre := nombresMoneda[moneda]
	if nombre == "" {
		nombre = moneda
	}
	return fmt.Sprintf("SON %s CON %02d/100 %s", NumeroEnLetras(entero), centimos, nombre)
}

// NumeroEnLetras convierte un entero no negativo a palabras en español.
func NumeroEnLetras(n int64) string {
	if n == 0 {
		return "CERO"
	}
	var partes []string
	if millones := n / 1_000_000; millones > 0 {
		if millones == 1 {
			partes = append(partes, "UN MILLON")
		} else {
			partes = append(partes, apocopar(NumeroEnLetras(millones))+" MILLONES")
		}
	}
	resto := n % 1_000_000
	if miles := resto / 1000; miles > 0 {
		if miles == 1 {
			partes = append(partes, "MIL")
		} else {
			partes = append(partes, apocopar(tresCifras(int(miles)))+" MIL")
		}
	}
	if c := resto % 1000; c > 0 {
		partes = append(partes, tresCifras(int(c)))
	}
	return strings.Join(partes, " ")
}

func tresCifras(n int) string {
	if n == 100 {
		return "CIEN"
	}
	var partes []string
	if c := n / 100; c > 0 {
		partes = append(partes, centenas[c])
	}
	r := n % 100
	switch {
	case r == 0:
	case r < 30:
		partes = append(partes, unidades[r])
	default:
		d := decenas[r/10]
		if u := r % 10; u > 0 {
			d += " Y " + unidades[u]
		}
		partes = append(partes, d)
	}
	return strings.Join(partes, " ")
}

// apocopar: "VEINTIUNO MIL" -> "VEINTIUN MIL", "TREINTA Y UNO MIL" -> "TREINTA Y UN MIL".
func apocopar(s string) string {
	if strings.HasSuffix(s, "UNO") {
		return strings.TrimSuffix(s, "O")
	}
	return s
}
