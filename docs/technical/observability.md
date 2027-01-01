# Observability

## Overview

The application exposes Prometheus metrics to provide visibility into HTTP request behaviour and PostgreSQL connection-pool usage. Prometheus collects these metrics, while Grafana provides dashboards and alerting.

The implementation uses a dedicated Prometheus registry created during application startup. HTTP metrics are recorded by middleware, and database metrics are collected from the `database/sql` connection pool.

The observability stack consists of:

- **Go API:** Exposes application metrics through `GET /metrics`.
- **Prometheus:** Scrapes the API metrics endpoint every 15 seconds.
- **Grafana:** Visualizes metrics through a provisioned dashboard and evaluates alert rules.

Distributed tracing and cross-service telemetry propagation are not currently implemented.

## Architecture

### Metrics Initialization

`run()` in [`cmd/api/main.go`](../../cmd/api/main.go) initializes metrics using `metrics.New()` before initializing the database.

The constructor creates a dedicated Prometheus registry and registers the HTTP collectors. The database statistics collector is registered after successful database initialization using `RegisterDBStats()`.

The registry is exposed through `Metrics.Handler()`, which uses `promhttp.HandlerFor()`.

The application registers only its explicitly defined HTTP and database collectors in this registry. Default Go runtime and process collectors are not registered.

### HTTP Metrics Middleware

`MetricsMiddleware()` in [`internal/http/metrics_middleware.go`](../../internal/http/metrics_middleware.go) records HTTP request metrics.

The middleware:

1. Excludes `GET /metrics` from application request metrics.
2. Increments the in-flight request gauge.
3. Determines the registered route pattern using `http.ServeMux.Handler()`.
4. Uses `unmatched` when no route pattern is available.
5. Records the response status and request duration after the handler completes.
6. Decrements the in-flight gauge using deferred cleanup.

The middleware uses registered route patterns rather than raw URL paths for the `route` label. This avoids creating a separate time series for every resource identifier.

The HTTP middleware is composed in `cmd/api/main.go` in this order:

1. Request ID middleware.
2. Request logging middleware.
3. Metrics middleware.
4. HTTP router.

The metrics endpoint is registered in [`cmd/api/router.go`](../../cmd/api/router.go).

### HTTP Metrics

The following metrics are registered:

| Metric                          | Type      | Labels                      | Description                                |
| ------------------------------- | --------- | --------------------------- | ------------------------------------------ |
| `http_requests_total`           | Counter   | `method`, `route`, `status` | Total completed application HTTP requests  |
| `http_request_duration_seconds` | Histogram | `method`, `route`           | HTTP request duration in seconds           |
| `http_requests_in_flight`       | Gauge     | None                        | Number of requests currently being handled |

The request counter records the HTTP method, matched route pattern, and response status code.

The duration histogram uses Prometheus default histogram buckets. Prometheus exposes the corresponding `_bucket`, `_sum`, and `_count` time series.

The in-flight gauge increases before the request handler executes and decreases when the middleware returns.

Requests without a matching route pattern are grouped under the `unmatched` route label.

### Database Connection-Pool Metrics

`internal/metrics/db_collector.go` implements a custom Prometheus collector using the `database/sql` `DBStats` interface.

The collector reads connection-pool statistics through `db.Stats()`.

| Metric                                       | Type    | Description                                               |
| -------------------------------------------- | ------- | --------------------------------------------------------- |
| `db_connections_open`                        | Gauge   | Number of currently open connections                      |
| `db_connections_in_use`                      | Gauge   | Number of connections currently in use                    |
| `db_connections_idle`                        | Gauge   | Number of idle connections                                |
| `db_connections_wait_count_total`            | Counter | Total number of waits for a connection                    |
| `db_connections_wait_duration_seconds_total` | Counter | Cumulative time spent waiting for connections, in seconds |
| `db_connections_max_open`                    | Gauge   | Configured maximum number of open connections             |

The wait-count and wait-duration metrics are cumulative statistics. PromQL functions such as `rate()` and `increase()` can be used to examine changes over time.

These metrics describe the Go database connection pool. They do not directly measure PostgreSQL query execution time or database server resource utilization.

## Prometheus Configuration

The Prometheus configuration is stored in [`deploy/prometheus/prometheus.yml`](../../deploy/prometheus/prometheus.yml).

The scrape configuration uses:

- Job name: `go-order-management`
- Metrics path: `/metrics`
- Scrape interval: 15 seconds
- Target: `host.docker.internal:8080`

The target allows the Prometheus container to scrape the API running on the host machine.

This target is intended for the local development environment. It must be
updated when the API and Prometheus run in a different deployment topology.

## Grafana Dashboard

The dashboard is provisioned from [`deploy/grafana/dashboards/http-request-rate.json`](../../deploy/grafana/dashboards/http-request-rate.json).

It contains 12 panels covering HTTP traffic, request latency, in-flight requests, and database connection-pool behaviour.

### HTTP Panels

| Panel                         | Purpose                                                          |
| ----------------------------- | ---------------------------------------------------------------- |
| HTTP Request Rate             | Displays request rate grouped by route                           |
| HTTP Request Duration (p50)   | Displays median request duration by route                        |
| HTTP Request Duration (p90)   | Displays 90th-percentile request duration by route               |
| HTTP Request Duration (p99)   | Displays 99th-percentile request duration by route               |
| HTTP 5xx Error Rate           | Displays the percentage of HTTP requests returning server errors |
| HTTP Requests In Flight       | Displays the current number of in-flight requests                |
| Average HTTP Request Duration | Displays average request duration across routes                  |

The latency percentile panels use `histogram_quantile()` over the rate of histogram buckets.

The route-level request-rate and percentile panels exclude the `unmatched` route.

### Database Panels

| Panel                          | Purpose                                                                             |
| ------------------------------ | ----------------------------------------------------------------------------------- |
| DB Open Connections            | Displays currently open database connections                                        |
| DB Connections In Use          | Displays connections currently in use                                               |
| DB Connections Idle            | Displays idle connections                                                           |
| DB Connection Pool Utilization | Displays the percentage of the configured maximum connection count currently in use |
| DB Connection Wait Rate        | Displays the rate of connection-pool waits                                          |

The connection-pool utilization panel compares connections in use with the configured maximum number of open connections.

The connection wait panel applies `rate()` to the cumulative wait-count metric.

## Alerting

Grafana alert rules are provisioned through [`deploy/grafana/provisioning/alerting/alert-rules.yml`](../../deploy/grafana/provisioning/alerting/alert-rules.yml).

The current alert is named **High HTTP 5xx Error Rate**.

Its configuration is:

| Setting             | Value                               |
| ------------------- | ----------------------------------- |
| Condition           | HTTP 5xx error rate greater than 5% |
| Evaluation window   | 5 minutes                           |
| Evaluation interval | 1 minute                            |
| Pending period      | 1 minute                            |
| No-data state       | NoData                              |
| Error state         | Error                               |

The alert calculates the percentage of HTTP requests returning 5xx responses over the preceding five minutes.

The query uses `or vector(0)` to handle missing request series and `clamp_min()` to prevent division by a zero denominator.

The configured notification receiver is `Go Order Management Alerts`. Its email contact point is provisioned in [`deploy/grafana/provisioning/alerting/contact-points.yml`](../../deploy/grafana/provisioning/alerting/contact-points.yml).

Email delivery also depends on the SMTP configuration supplied to Grafana through the deployment environment.

## Testing

Metrics tests are implemented in:

- [`internal/metrics/metrics_test.go`](../../internal/metrics/metrics_test.go)
- [`internal/http/metrics_middleware_test.go`](../../internal/http/metrics_middleware_test.go)
- [`cmd/api/router_test.go`](../../cmd/api/router_test.go)

The HTTP metrics middleware tests cover:

- Request counter updates for different methods and status codes.
- Default `200 OK` status handling.
- Server error recording.
- Unmatched route handling.
- In-flight gauge behaviour.
- Request duration histogram observations.
- Exclusion of the `/metrics` endpoint from application request metrics.

The metrics package tests cover registry exposition and database statistics collection.

The router tests cover the API route registration, including the metrics endpoint.

Run the relevant package tests from the repository root:

```cmd
go test ./internal/metrics ./internal/http ./cmd/api -count=1
```

## Current Limitations

- Prometheus uses a host-specific scrape target (`host.docker.internal:8080`), so the current configuration is intended for local development where the API runs on the host and Prometheus runs in Docker.
- The metrics registry currently exposes application HTTP and database connection-pool metrics. It does not register Go runtime or process collectors.
- HTTP metrics do not include request or response sizes.
- Database metrics describe connection-pool behaviour, not individual SQL query duration or query performance.
- No distributed tracing or cross-service trace propagation is implemented.
- The dashboard's HTTP 5xx percentage query does not currently use the same denominator protection as the provisioned alert query.
- The alert query's zero fallback can interpret an absence of request traffic as a zero error rate. A separate telemetry-availability alert would be needed to distinguish inactivity from missing telemetry.
- Metrics are collected only while the API is running and Prometheus can scrape its endpoint.
- Prometheus and Grafana use persistent Docker volumes, so their stored data has a lifecycle separate from the API process.

## Related Documentation

- [Logging](logging.md)
- [Database](database.md)
- [HTTP Server](http-server.md)
- [Local Development Setup](../development/local-setup.md)
- [Observability Development Guide](../development/observability.md)
