// Package firma carga certificados digitales y firma los XML UBL con XMLDSig
// (firma enveloped, C14N inclusiva) dentro de ext:UBLExtensions, como exige SUNAT.
package firma

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	_ "crypto/sha1" // registra SHA-1 para firmas RSA-SHA1
	_ "crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"math/big"
	"os"
	"time"

	"github.com/beevik/etree"
	dsig "github.com/russellhaering/goxmldsig"
	"software.sslmate.com/src/go-pkcs12"
)

// Certificado contiene la clave privada y el certificado X.509 del emisor.
// Implementa dsig.X509KeyStore.
type Certificado struct {
	Clave *rsa.PrivateKey
	Cert  *x509.Certificate
}

func (c *Certificado) GetKeyPair() (*rsa.PrivateKey, []byte, error) {
	return c.Clave, c.Cert.Raw, nil
}

// CargarPFX lee un certificado .pfx/.p12 protegido con contraseña.
func CargarPFX(ruta, clave string) (*Certificado, error) {
	data, err := os.ReadFile(ruta)
	if err != nil {
		return nil, err
	}
	c, err := LeerPFX(data, clave)
	if err != nil {
		return nil, fmt.Errorf("leyendo %s: %w", ruta, err)
	}
	return c, nil
}

// LeerPFX lee un certificado .pfx/.p12 desde memoria.
func LeerPFX(data []byte, clave string) (*Certificado, error) {
	key, cert, _, err := pkcs12.DecodeChain(data, clave)
	if err != nil {
		return nil, err
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("el certificado no tiene una clave RSA (SUNAT requiere RSA)")
	}
	return &Certificado{Clave: rsaKey, Cert: cert}, nil
}

// GenerarPrueba crea un certificado autofirmado, válido solo para el ambiente Beta de SUNAT.
func GenerarPrueba(ruc, razonSocial string) (*Certificado, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   razonSocial,
			SerialNumber: ruc,
			Organization: []string{razonSocial},
			Country:      []string{"PE"},
		},
		NotBefore:   time.Now().Add(-time.Hour),
		NotAfter:    time.Now().AddDate(2, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageContentCommitment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &Certificado{Clave: key, Cert: cert}, nil
}

// GuardarPFX escribe el certificado en formato .pfx con contraseña.
func (c *Certificado) GuardarPFX(ruta, clave string) error {
	data, err := c.PFX(clave)
	if err != nil {
		return err
	}
	return os.WriteFile(ruta, data, 0o600)
}

// PFX devuelve el certificado en formato .pfx con contraseña.
func (c *Certificado) PFX(clave string) ([]byte, error) {
	return pkcs12.Modern.Encode(c.Clave, c.Cert, nil, clave)
}

// Firmador firma documentos UBL.
type Firmador struct {
	Cert *Certificado
	// Hash: crypto.SHA256 (por defecto) o crypto.SHA1.
	Hash crypto.Hash
	// IDFirma es el atributo Id del elemento ds:Signature.
	IDFirma string
}

// Firmar inserta la firma en ext:UBLExtensions/ext:UBLExtension/ext:ExtensionContent
// y devuelve el valor resumen (DigestValue) que va en la representación impresa.
func (f *Firmador) Firmar(doc *etree.Document) (string, error) {
	root := doc.Root()
	if root == nil {
		return "", errors.New("documento vacío")
	}
	destino := root.FindElement("./ext:UBLExtensions/ext:UBLExtension/ext:ExtensionContent")
	if destino == nil {
		return "", errors.New("no se encontró ext:UBLExtensions/ext:UBLExtension/ext:ExtensionContent")
	}
	if len(destino.ChildElements()) > 0 {
		return "", errors.New("el documento ya está firmado")
	}

	ctx := dsig.NewDefaultSigningContext(f.Cert)
	ctx.Canonicalizer = dsig.MakeC14N10RecCanonicalizer()
	ctx.Hash = f.Hash
	if ctx.Hash == 0 {
		ctx.Hash = crypto.SHA256
	}

	sig, err := ctx.ConstructSignature(root, true)
	if err != nil {
		return "", fmt.Errorf("firmando: %w", err)
	}
	if f.IDFirma != "" {
		sig.CreateAttr("Id", f.IDFirma)
	}
	destino.AddChild(sig)

	dv := sig.FindElement(".//DigestValue")
	if dv == nil {
		return "", errors.New("la firma no contiene DigestValue")
	}
	return dv.Text(), nil
}
