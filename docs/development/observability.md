# Observability Development Guide

This guide describes how to run and verify the local Prometheus and Grafana monitoring stack for the Go Order Management API.

The monitoring stack runs in Docker Compose, while the Go API runs directly on the host machine.

## Prerequisites

The following tools and services are required:

- Docker Desktop with Docker Compose support.
- Go, configured as described in the [local development setup guide](local-setup.md).
- PostgreSQL, running and accessible to the API.
- A configured API environment, including `DATABASE_URL`.

The API listens on port `8080` by default. Prometheus and Grafana use ports `9090` and `3000`, respectively.

Ensure these ports are available before starting the services.

## Configure Grafana Environment Variables

Grafana uses environment variables for its administrator account and email notification configuration.

The repository provides `.env.example` as the template for these values.

From the repository root, create or update the local `.env` file:

```powershell
Copy-Item .env.example .env
```

If `.env` already exists, do not overwrite it. Edit the existing file and add or update the required variables.

The monitoring configuration uses the following variables:

| Variable                    | Purpose                                    |
| --------------------------- | ------------------------------------------ |
| `GRAFANA_ADMIN_USER`        | Grafana administrator username             |
| `GRAFANA_ADMIN_PASSWORD`    | Grafana administrator password             |
| `GRAFANA_SMTP_USER`         | Gmail account used for SMTP authentication |
| `GRAFANA_SMTP_PASSWORD`     | Gmail application password                 |
| `GRAFANA_SMTP_FROM_ADDRESS` | Sender email address                       |
| `GRAFANA_ALERT_EMAIL`       | Email recipient for alert notifications    |

Replace the placeholders with locally configured values. Do not commit actual credentials to source control.

The Compose file passes these variables to the Grafana container. Docker Compose reads the repository-root `.env` file for variable substitution.

The SMTP configuration uses Gmail on port `587` with mandatory STARTTLS. Email notifications require valid SMTP credentials and an accessible SMTP service.

## Start the Monitoring Stack

From the repository root, validate the Compose configuration. If validation succeeds, start the monitoring services.

```powershell
docker compose config --quiet
docker compose up -d
```

This starts the Prometheus and Grafana containers in detached mode.

Check their status:

```powershell
docker compose ps
```

Both services should eventually report a running state.

Inspect container logs if a service does not start:

```powershell
docker compose logs prometheus
docker compose logs grafana
```

## Start the Go API

The API must be running for Prometheus to collect application metrics.

Open a separate terminal at the repository root and start the API:

```powershell
go run ./cmd/api
```

The API initializes its configuration and PostgreSQL connection before starting the HTTP server.

If the database is unavailable or the application configuration is invalid, the API does not start.

The default API address is:

```text
http://localhost:8080
```

## Verify the API Metrics Endpoint

Open another terminal and request the metrics endpoint:

```powershell
Invoke-WebRequest http://localhost:8080/metrics
```

The response should contain Prometheus exposition-format metrics, including:

- `http_requests_total`
- `http_request_duration_seconds`
- `http_requests_in_flight`
- `db_connections_open`
- `db_connections_in_use`
- `db_connections_idle`

The HTTP metrics may not have request label series until application requests have been handled.

The database metrics are collected from the application's connection pool.

The metrics endpoint itself is excluded from application HTTP request metrics.

## Verify Prometheus

Open the Prometheus web interface:

[http://localhost:9090](http://localhost:9090)

Navigate to **Status → Targets**.

The `go-order-management` scrape target should eventually show as `UP`.

The target is configured as:

```text
host.docker.internal:8080
```

Prometheus scrapes the API every 15 seconds.

If the target reports `DOWN`, verify that:

1. The Go API is running.
2. The API is listening on port `8080`.
3. The `/metrics` endpoint is accessible from the host.
4. Docker Desktop allows the Prometheus container to reach the host through `host.docker.internal`.
5. The Prometheus container logs do not report configuration or connection errors.

Prometheus can also be queried directly to inspect collected metrics.

For example:

```promql
http_requests_total
```

To inspect request rates:

```promql
sum by (route) (rate(http_requests_total[5m]))
```

To inspect database connection-pool utilization:

```promql
100 * db_connections_in_use / clamp_min(db_connections_max_open, 1)
```

## Access Grafana

Open:

[http://localhost:3000](http://localhost:3000)

Sign in using the administrator username and password configured through:

- `GRAFANA_ADMIN_USER`
- `GRAFANA_ADMIN_PASSWORD`

The Prometheus datasource is provisioned automatically using the Docker service address:

```text
http://prometheus:9090
```

The dashboard is provisioned under the `Go Order Management` folder.

Open the provisioned HTTP request and database connection-pool dashboard to inspect application metrics.

The dashboard includes HTTP request rate, latency percentiles, server error rate, in-flight requests, and database connection-pool statistics.

## Verify Alerting

The Grafana alert rule `High HTTP 5xx Error Rate` is provisioned automatically.

It evaluates whether the HTTP 5xx error rate exceeds 5% over a five-minute window, with a one-minute evaluation interval and a one-minute pending period.

The notification contact point is named:

```text
Go Order Management Alerts
```

Its recipient is supplied through `GRAFANA_ALERT_EMAIL`.

To inspect alert configuration:

1. Open Grafana.
2. Navigate to **Alerting → Alert rules**.
3. Locate `High HTTP 5xx Error Rate`.
4. Inspect its evaluation state and recent evaluations.

To inspect the email contact point:

1. Navigate to **Alerting → Contact points**.
2. Locate `Go Order Management Alerts`.
3. Verify the configured recipient.

A configured contact point does not by itself prove successful email delivery. SMTP connectivity and credentials must also be valid.

## Stop the Monitoring Stack

Stop the containers without deleting their persistent volumes:

```powershell
docker compose down
```

This stops and removes the Compose containers and network. The Prometheus and Grafana named volumes remain available for subsequent starts.

To start the stack again:

```powershell
docker compose up -d
```

Avoid using:

```powershell
docker compose down -v
```

The `-v` option removes the Compose-managed named volumes and can delete stored Prometheus and Grafana data.

Stop the Go API separately using `Ctrl+C` in the terminal running the application.

## Troubleshooting

### Prometheus target is DOWN

Verify that the API is running and that the host can access:

```powershell
Invoke-WebRequest http://localhost:8080/metrics
```

If the host request succeeds but Prometheus cannot scrape the endpoint, inspect Docker networking and the Prometheus target configuration.

### Grafana cannot connect to Prometheus

Verify that both containers are running:

```powershell
docker compose ps
```

The Grafana datasource uses:

```text
http://prometheus:9090
```

This hostname is resolved through the Docker Compose network. Do not replace it with `localhost:9090` inside the Grafana container.

### Grafana does not start

Inspect its logs:

```powershell
docker compose logs grafana
```

Verify that the required Grafana environment variables are defined in the repository-root `.env` file.

### Email notifications are not delivered

Verify:

- The Gmail SMTP username.
- The Gmail application password.
- The sender address.
- The alert recipient.
- SMTP connectivity and Grafana logs.

A Gmail application password is used instead of a regular Gmail account password when application-password authentication is configured.

Never share SMTP credentials in logs, screenshots, issues, or source-control commits.

### Dashboard has no data

Verify that the API is running and the Prometheus scrape target is `UP`.

Check whether Prometheus has collected the required metrics and whether the selected Grafana time range includes the period during which requests were handled.

A newly started monitoring stack may initially show empty panels until the first scrape and application traffic occur.

## Current Scope

The local monitoring configuration uses Docker Compose and a host-based API scrape target.

It is intended for local development and experimentation. It does not currently define a production deployment, high-availability monitoring setup, remote storage, or a centralized alert-management service.

Prometheus and Grafana data are stored in local Docker volumes and are not automatically backed up.
