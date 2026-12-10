package secreto

import (
	"bytes"
	"testing"
)

func TestCifrarDescifrar(t *testing.T) {
	c, err := Nuevo(NuevaClave())
	if err != nil {
		t.Fatal(err)
	}
	orig := []byte("moddatos")
	cif := c.Cifrar(orig)
	if bytes.Contains(cif, orig) {
		t.Fatal("el texto cifrado contiene el original")
	}
	des, err := c.Descifrar(cif)
	if err != nil || !bytes.Equal(des, orig) {
		t.Fatalf("descifrado %q, %v", des, err)
	}

	otro, _ := Nuevo(NuevaClave())
	if _, err := otro.Descifrar(cif); err == nil {
		t.Fatal("se esperaba error al descifrar con otra clave")
	}
	if _, err := Nuevo("corta"); err == nil {
		t.Fatal("se esperaba error con clave inválida")
	}
}
