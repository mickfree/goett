// Package secreto cifra y descifra datos sensibles (claves SOL, certificados)
// con AES-256-GCM usando una clave maestra.
package secreto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

type Cifrador struct {
	aead cipher.AEAD
}

// NuevaClave genera una clave maestra aleatoria en base64 (32 bytes).
func NuevaClave() string {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(k)
}

// Nuevo crea un cifrador a partir de una clave maestra en base64 de 32 bytes.
func Nuevo(claveB64 string) (*Cifrador, error) {
	if claveB64 == "" {
		return nil, errors.New("falta la clave maestra (GOETT_CLAVE_MAESTRA); genera una con: goettd clave-maestra")
	}
	k, err := base64.StdEncoding.DecodeString(claveB64)
	if err != nil {
		return nil, fmt.Errorf("clave maestra no es base64 válido: %w", err)
	}
	if len(k) != 32 {
		return nil, fmt.Errorf("la clave maestra debe tener 32 bytes (tiene %d)", len(k))
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cifrador{aead: aead}, nil
}

// Cifrar devuelve nonce || texto cifrado.
func (c *Cifrador) Cifrar(datos []byte) []byte {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return c.aead.Seal(nonce, nonce, datos, nil)
}

func (c *Cifrador) Descifrar(datos []byte) ([]byte, error) {
	n := c.aead.NonceSize()
	if len(datos) < n {
		return nil, errors.New("dato cifrado demasiado corto")
	}
	out, err := c.aead.Open(nil, datos[:n], datos[n:], nil)
	if err != nil {
		return nil, errors.New("no se pudo descifrar (¿clave maestra distinta?)")
	}
	return out, nil
}
