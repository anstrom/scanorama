# Scanorama Docker Configuration

This directory holds the Docker Compose stacks for local development and testing.
They run supporting services only — PostgreSQL and scan targets — while scanorama itself
runs on the host via `make dev`.

There is no supported Docker Compose deployment of scanorama. To deploy it, use the
clone-and-install path in the main [README](../README.md#quick-start).

```
docker/
├── README.md                 # This file
├── docker-compose.dev.yml    # Development database, tools and scan targets
└── docker-compose.test.yml   # Ephemeral database for integration tests
```

## `docker-compose.dev.yml` — Development

| Service | Profile | Port | Notes |
|---|---|---|---|
| `postgres` | (default) | 5432 | Database `scanorama_dev`, user `scanorama_dev`, password `dev_password` |
| `pgadmin` | `tools` | 5050 | pgAdmin UI, login `dev@scanorama.local` / `dev_password` |
| `nginx-test` | `targets` | 8081 | HTTP target for scan testing |
| `ssh-test` | `targets` | 2222 | SSH target, user `testuser` / `test_password` |

The dev database matches `config/environments/config.dev.yaml`. A host PostgreSQL already
listening on 5432 (e.g. Homebrew) captures `localhost` connections and causes
`role "scanorama_dev" does not exist`.

```bash
make dev-db-up     # start postgres (make dev does this for you)
make dev-targets   # start the nginx and SSH scan targets
make dev-db-shell  # psql into the dev database
make dev-down      # stop everything, keep data
make dev-nuke      # stop everything and delete the data volumes

# pgAdmin
docker compose -f docker/docker-compose.dev.yml --profile tools up -d
```

## `docker-compose.test.yml` — Testing

A single PostgreSQL on port **5433** (database `scanorama_test`, user `test_user`), backed by
tmpfs so every run starts clean. It never conflicts with the dev database on 5432.

```bash
make test-db-up    # start it (make test does this for you)
make test-db-down  # stop it and discard the data
```

## Release images

Each release publishes `ghcr.io/anstrom/scanorama` (built from `Dockerfile.goreleaser`, amd64
and arm64). The image runs scanorama as a non-root user, so nmap has no raw-socket access in
it and SYN/OS-detection scans don't work (see [#554](https://github.com/anstrom/scanorama/issues/554)). It is not a supported deployment.
