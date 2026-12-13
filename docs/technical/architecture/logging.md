# Logging and Metrics Architecture

This document describes the structured logging and metrics collection implemented in Scanorama.

## Overview

Scanorama implements observability through two packages:

- **`internal/logging`** - Structured logging with `slog`
- **`internal/metrics`** - Prometheus metrics

## Structured Logging (`internal/logging`)

### Design Goals

- Replace traditional `fmt.Printf` and `log.Printf` with structured logging
- Support both human-readable text and machine-parseable JSON formats
- Provide context-aware logging for different components
- Enable configurable log levels and outputs

### Architecture

```go
type Logger struct {
    *slog.Logger
    config Config
}

type Config struct {
    Level     LogLevel  // debug, info, warn, error
    Format    LogFormat // text, json
    Output    string    // stdout, stderr, or file path
    AddSource bool      // include source file information
}
```

### Integration Points

1. **CLI Initialization**: Logging is initialized in `cmd/cli/root.go` after configuration loading
2. **Configuration**: Logging config is part of main application config
3. **Component-Specific Loggers**: Specialized functions for scans, discovery, database, daemon

### Usage Patterns

```go
// Basic logging
logging.Info("Operation started", "component", "scanner")
logging.Error("Operation failed", "error", err)

// Component-specific logging
logging.InfoScan("Scanning target", "192.168.1.1", "ports", "80,443")
logging.ErrorDatabase("Query failed", err, "table", "hosts")

// Contextual logging
logger := logging.Default().With("component", "discovery")
logger.Info("Network scan complete", "hosts_found", 42)
```

## Metrics Collection (`internal/metrics`)

### Design Goals

- Collect performance and operational metrics
- Support standard metric types (counters, gauges, histograms)
- Enable monitoring of scan performance and system health
- Export metrics to Prometheus via the `/metrics` endpoint (using `prometheus/client_golang`)

### Architecture

Metrics are Prometheus metrics. `PrometheusMetrics` in `internal/metrics/prometheus.go`
registers collectors with `prometheus/client_golang` and serves them at `GET /metrics`
in Prometheus exposition format. A background goroutine refreshes system-level gauges
(Go runtime memory stats) every 5 seconds.

The in-memory `Registry` in `internal/metrics/metrics.go` is a no-op kept for interface
compatibility with existing call sites; it records nothing.

### Metric Names

All metrics are registered in `internal/metrics/prometheus.go` under the `scanorama_`
prefix, for example `scanorama_scan_total`, `scanorama_scan_duration_seconds`,
`scanorama_discovery_hosts_total`, `scanorama_database_queries_total` and
`scanorama_api_requests_total`. Refer to that file for the full list.

### Usage

HTTP request counts, durations and errors are recorded by the API server's
logging middleware through `PrometheusMetrics` (`IncrementHTTPRequests`,
`RecordHTTPDuration`, `IncrementHTTPErrors`), labelled by route template.

## Configuration Integration

All observability features are configured through the main application configuration:

```yaml
# config.yaml
logging:
  level: info
  format: text
  output: stdout
  add_source: false

# Scan concurrency and rate limiting
scanning:
  worker_pool_size: 10
  max_concurrent_targets: 100
  rate_limit:
    enabled: true
    requests_per_second: 100
```

## Performance Considerations

### Logging Performance

- Structured logging adds minimal overhead compared to traditional logging
- JSON format is slightly slower than text but provides better machine parsing
- File output requires disk I/O but provides persistence
- Source location adds overhead and should only be enabled for debugging

### Metrics Performance

- Prometheus collectors are goroutine-safe and add minimal overhead per observation

## Troubleshooting

### Common Issues

1. **High Memory Usage**: Reduce worker pool size or queue size
2. **Slow Performance**: Increase worker pool size or disable rate limiting
3. **Missing Logs**: Check log level configuration and output destination

### Debugging

Enable debug logging to see detailed operation information:

```yaml
logging:
  level: debug
  add_source: true
```

Monitor metrics to identify performance bottlenecks by scraping `GET /metrics`.
