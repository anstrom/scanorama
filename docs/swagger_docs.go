// Package docs holds the general information of the Scanorama API spec and
// the files generated from it (docs/swagger).
//
// Endpoints are documented on the handlers that serve them, under
// internal/api, with the types those handlers decode and encode. Run
// `make docs` to regenerate the OpenAPI files and the frontend types.
package docs

// @title Scanorama API
// @version 1.0
// @description REST API for Scanorama, a self-hosted network scanning and asset inventory service.
// @description
// @description It covers host discovery, port scanning with nmap, scan profiles and schedules, networks
// @description and exclusions, devices, alerts and webhooks. Live scan and discovery progress is
// @description delivered over WebSocket. The version above is the API version served under `/api/v1`;
// @description `GET /version` reports the version of the running build.
// @description
// @description ## Authentication
// @description Most endpoints require API key authentication. Include your API key in the `X-API-Key` header.
// @description The web UI instead signs in via `POST /auth/session` and authenticates with a session cookie.
// @description Public endpoints (health, status, version, metrics) do not require authentication.
//
// @security ApiKeyAuth
//
// @contact.name Scanorama Support
// @contact.url https://github.com/anstrom/scanorama
//
// @license.name MIT
// @license.url https://github.com/anstrom/scanorama/blob/main/LICENSE
//
// @host localhost:8080
// @BasePath /api/v1
//
// @securityDefinitions.apikey ApiKeyAuth
// @in header
// @name X-API-Key
// @description API key for authentication
