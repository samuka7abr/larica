// Package testenv starts the real dependencies used by integration tests.
package testenv

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const postgresImage = "postgres:17-alpine"

// Postgres is a server set up by the same script as the local environment.
type Postgres struct {
	container testcontainers.Container
	address   string
	passwords map[string]string
}

// StartPostgres creates one database and one user for each service.
func StartPostgres(ctx context.Context, services ...string) (*Postgres, error) {
	pg := &Postgres{passwords: map[string]string{"postgres": rand.Text()}}
	env := map[string]string{
		"POSTGRES_PASSWORD": pg.passwords["postgres"],
		"SERVICES":          strings.Join(services, " "),
	}
	for _, service := range services {
		pg.passwords[service] = rand.Text()
		env[strings.ToUpper(service)+"_DB_PASSWORD"] = pg.passwords[service]
	}

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        postgresImage,
			ExposedPorts: []string{"5432/tcp"},
			Env:          env,
			Files: []testcontainers.ContainerFile{{
				HostFilePath:      filepath.Join(repositoryRoot(), "compose", "postgres", "init.sh"),
				ContainerFilePath: "/docker-entrypoint-initdb.d/init.sh",
				FileMode:          0o755,
			}},
			// The server restarts after the init scripts, hence the second occurrence.
			WaitingFor: wait.ForAll(
				wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
				wait.ForListeningPort("5432/tcp"),
			),
		},
		Started: true,
	})
	if err != nil {
		return nil, fmt.Errorf("start postgres: %w", err)
	}
	pg.container = container

	pg.address, err = container.PortEndpoint(ctx, "5432/tcp", "")
	if err != nil {
		return nil, fmt.Errorf("postgres address: %w", err)
	}
	return pg, nil
}

// URL returns the connection string of a user for a database. The user
// "postgres" is the superuser.
func (p *Postgres) URL(user, database string) string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, p.passwords[user]),
		Host:     p.address,
		Path:     database,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

// Terminate removes the container.
func (p *Postgres) Terminate(ctx context.Context) error {
	return p.container.Terminate(ctx)
}

func repositoryRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}
