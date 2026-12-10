package almacen

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"goett/internal/dominio"
)

// Empresa es un emisor con sus credenciales ya descifradas.
type Empresa struct {
	ID         string
	Emisor     dominio.Emisor
	Ambiente   string // beta o produccion
	SolUsuario string
	SolClave   string
	CertPFX    []byte
	CertClave  string
	Activa     bool
	Creado     time.Time
}

type EmpresaNueva struct {
	Emisor     dominio.Emisor
	Ambiente   string
	SolUsuario string
	SolClave   string
	CertPFX    []byte
	CertClave  string
}

func (a *Almacen) requiereCifrador() error {
	if a.cif == nil {
		return errors.New("operación requiere la clave maestra (GOETT_CLAVE_MAESTRA)")
	}
	return nil
}

func (a *Almacen) CrearEmpresa(ctx context.Context, n EmpresaNueva) (string, error) {
	if err := a.requiereCifrador(); err != nil {
		return "", err
	}
	dir, err := json.Marshal(n.Emisor.Direccion)
	if err != nil {
		return "", err
	}
	var id string
	err = a.pool.QueryRow(ctx, `
		INSERT INTO empresas (ruc, razon_social, nombre_comercial, direccion, ambiente,
		                      sol_usuario, sol_clave, cert_pfx, cert_clave)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id::text`,
		n.Emisor.RUC, n.Emisor.RazonSocial, n.Emisor.NombreComercial, dir, n.Ambiente,
		n.SolUsuario, a.cif.Cifrar([]byte(n.SolClave)), a.cif.Cifrar(n.CertPFX), a.cif.Cifrar([]byte(n.CertClave)),
	).Scan(&id)
	if err != nil && strings.Contains(err.Error(), "empresas_ruc_key") {
		return "", fmt.Errorf("ya existe una empresa con RUC %s", n.Emisor.RUC)
	}
	return id, err
}

const colsEmpresa = `id::text, ruc, razon_social, nombre_comercial, direccion, ambiente,
	sol_usuario, sol_clave, cert_pfx, cert_clave, activa, creado`

func (a *Almacen) leerEmpresa(row pgx.Row) (*Empresa, error) {
	if err := a.requiereCifrador(); err != nil {
		return nil, err
	}
	var e Empresa
	var dir []byte
	var solClave, pfx, certClave []byte
	err := row.Scan(&e.ID, &e.Emisor.RUC, &e.Emisor.RazonSocial, &e.Emisor.NombreComercial, &dir, &e.Ambiente,
		&e.SolUsuario, &solClave, &pfx, &certClave, &e.Activa, &e.Creado)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoEncontrado
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(dir, &e.Emisor.Direccion); err != nil {
		return nil, err
	}
	b, err := a.cif.Descifrar(solClave)
	if err != nil {
		return nil, err
	}
	e.SolClave = string(b)
	if e.CertPFX, err = a.cif.Descifrar(pfx); err != nil {
		return nil, err
	}
	if b, err = a.cif.Descifrar(certClave); err != nil {
		return nil, err
	}
	e.CertClave = string(b)
	return &e, nil
}

func (a *Almacen) ObtenerEmpresa(ctx context.Context, id string) (*Empresa, error) {
	return a.leerEmpresa(a.pool.QueryRow(ctx, `SELECT `+colsEmpresa+` FROM empresas WHERE id = $1`, id))
}

func (a *Almacen) EmpresaPorRUC(ctx context.Context, ruc string) (*Empresa, error) {
	return a.leerEmpresa(a.pool.QueryRow(ctx, `SELECT `+colsEmpresa+` FROM empresas WHERE ruc = $1`, ruc))
}

type EmpresaResumen struct {
	ID, RUC, RazonSocial, Ambiente string
	Activa                         bool
	Comprobantes                   int64
}

func (a *Almacen) ListarEmpresas(ctx context.Context) ([]EmpresaResumen, error) {
	rows, err := a.pool.Query(ctx, `
		SELECT e.id::text, e.ruc, e.razon_social, e.ambiente, e.activa,
		       (SELECT count(*) FROM comprobantes c WHERE c.empresa_id = e.id)
		FROM empresas e ORDER BY e.creado`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (EmpresaResumen, error) {
		var e EmpresaResumen
		err := r.Scan(&e.ID, &e.RUC, &e.RazonSocial, &e.Ambiente, &e.Activa, &e.Comprobantes)
		return e, err
	})
}

// CrearAPIKey genera una clave nueva para la empresa. La clave solo se devuelve
// esta vez: en la base de datos queda únicamente su hash.
func (a *Almacen) CrearAPIKey(ctx context.Context, empresaID, descripcion string) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	clave := "gtt_" + hex.EncodeToString(b)
	h := sha256.Sum256([]byte(clave))
	_, err := a.pool.Exec(ctx, `INSERT INTO api_keys (empresa_id, prefijo, hash, descripcion) VALUES ($1, $2, $3, $4)`,
		empresaID, clave[:12], h[:], descripcion)
	if err != nil {
		return "", err
	}
	return clave, nil
}

// Autenticar devuelve la empresa a la que pertenece la clave de API.
func (a *Almacen) Autenticar(ctx context.Context, clave string) (string, error) {
	h := sha256.Sum256([]byte(clave))
	var empresaID string
	err := a.pool.QueryRow(ctx, `
		UPDATE api_keys k SET ultimo_uso = now()
		FROM empresas e
		WHERE k.hash = $1 AND k.activa AND e.id = k.empresa_id AND e.activa
		RETURNING k.empresa_id::text`, h[:]).Scan(&empresaID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNoAutorizado
	}
	return empresaID, err
}
