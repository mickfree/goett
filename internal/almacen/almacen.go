// Package almacen es la capa de persistencia en PostgreSQL: empresas, claves
// de API, correlativos y comprobantes (que también funcionan como cola de envío).
package almacen

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"goett/internal/secreto"
)

//go:embed migraciones/*.sql
var migraciones embed.FS

var (
	ErrNoEncontrado = errors.New("no encontrado")
	ErrNoAutorizado = errors.New("clave de API inválida")
)

type Almacen struct {
	pool *pgxpool.Pool
	cif  *secreto.Cifrador
}

// Abrir conecta a PostgreSQL. cif puede ser nil si no se leerán ni escribirán secretos.
func Abrir(ctx context.Context, url string, cif *secreto.Cifrador) (*Almacen, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("conectando a PostgreSQL: %w", err)
	}
	return &Almacen{pool: pool, cif: cif}, nil
}

func (a *Almacen) Cerrar() { a.pool.Close() }

func (a *Almacen) Ping(ctx context.Context) error { return a.pool.Ping(ctx) }

// Migrar aplica las migraciones pendientes, en orden y una sola vez.
func (a *Almacen) Migrar(ctx context.Context) ([]string, error) {
	conn, err := a.pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()

	// Evita que dos procesos migren a la vez.
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(7263541)`); err != nil {
		return nil, err
	}
	defer conn.Exec(context.Background(), `SELECT pg_advisory_unlock(7263541)`)

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migraciones (
		version text PRIMARY KEY, aplicado timestamptz NOT NULL DEFAULT now())`); err != nil {
		return nil, err
	}

	archivos, err := fs.Glob(migraciones, "migraciones/*.sql")
	if err != nil {
		return nil, err
	}
	sort.Strings(archivos)

	var aplicadas []string
	for _, ruta := range archivos {
		version := strings.TrimSuffix(strings.TrimPrefix(ruta, "migraciones/"), ".sql")
		var existe bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migraciones WHERE version = $1)`, version).Scan(&existe); err != nil {
			return nil, err
		}
		if existe {
			continue
		}
		sql, err := migraciones.ReadFile(ruta)
		if err != nil {
			return nil, err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			tx.Rollback(ctx)
			return nil, fmt.Errorf("migración %s: %w", version, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migraciones (version) VALUES ($1)`, version); err != nil {
			tx.Rollback(ctx)
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		aplicadas = append(aplicadas, version)
	}
	return aplicadas, nil
}
