# Go Order Management

A Go backend engineering project focused on building a reliable order management system while exploring database consistency, concurrency, resilience, and distributed-systems concepts.

## Project Goals

- Design a maintainable backend architecture in Go.
- Build REST APIs for customers, products, inventory, and orders.
- Use PostgreSQL for persistence and transactional integrity.
- Handle concurrent requests without overselling inventory.
- Explore timeouts, cancellation, retries, and idempotency.
- Practice automated testing, observability, and performance analysis.
- Document engineering decisions and trade-offs.

## Project Scope

The system is being developed incrementally as a modular monolith. Architecture and technology choices are driven by concrete requirements rather than unnecessary complexity.

The initial focus is on correctness, transactional consistency, concurrency, and reliable HTTP behavior. Additional infrastructure and distributed-systems components will be introduced as the application evolves.

## Technology Stack

- **Language:** Go
- **Database:** PostgreSQL
- **Database access:** `database/sql` with the pgx standard-library adapter
- **API:** HTTP/REST using Go's `net/http`
- **Logging:** Structured logging with `log/slog`
- **Metrics:** Prometheus
- **Monitoring and alerting:** Grafana
- **Local monitoring infrastructure:** Docker Compose
- **Testing:** Go testing tools, HTTP test utilities, and PostgreSQL integration tests

Additional technologies will be introduced only when justified by the project's requirements.

## Development Roadmap

See [docs/roadmap.md](docs/roadmap.md) for the planned milestones and completion criteria.

## Project Status

**Status:** Core order-management functionality implemented. Reliability and observability improvements are in progress.

The current implementation includes:

### Application Foundation

- Modular monolith architecture with clearly defined package responsibilities.
- Environment-based configuration and validation, with optional local `.env` loading.
- Structured JSON logging.
- PostgreSQL connection initialization, connection-pool configuration, and startup connectivity verification.
- HTTP server configuration, timeouts, and graceful shutdown.

### Domain Modules

- Customer registration and retrieval.
- Product creation, validation, and retrieval.
- Inventory retrieval, physical quantity adjustments, stock reservations, and reservation releases.
- Order creation, retrieval, and paginated customer order listing.
- Order status management with validated state transitions.
- Product price snapshots captured when orders are created.

### Data Consistency and Reliability

- PostgreSQL transactions for operations that span multiple domain modules.
- Atomic inventory updates to protect available-stock invariants during concurrent reservations.
- Consistent product-ID ordering for inventory mutations to reduce deadlock risk.
- Transactional order creation, including inventory reservations and order persistence.
- Idempotent order creation using customer-scoped `Idempotency-Key` values.
- Request fingerprinting and duplicate-request handling.
- Rollback of idempotency claims when order creation fails.

### HTTP Reliability and Observability

- Server-generated request IDs returned through the `X-Request-ID` response header.
- Structured HTTP request logging with request ID, method, path, status, and duration.
- Separate liveness (`GET /health`) and database readiness (`GET /ready`) endpoints.
- Synchronous listener binding and explicit server lifecycle management.
- Graceful shutdown with timeout-based forced connection closure.
- Prometheus HTTP metrics for request counts, latency, and in-flight requests.
- PostgreSQL connection-pool metrics collected through `database/sql` statistics.
- Grafana dashboard with HTTP and database connection-pool panels.
- Grafana alerting for elevated HTTP 5xx error rates.

### Testing and Documentation

- Unit tests for application and domain behavior.
- PostgreSQL integration tests for persistence and transactional behavior.
- Concurrency tests for inventory reservations and order operations.
- Failure-path tests for transaction rollback, readiness checks, and server shutdown.
- Technical documentation covering architecture, configuration, logging, database access, HTTP server behavior, domain modules, and observability.

The application follows a modular monolith architecture. PostgreSQL provides the transactional boundaries needed to keep related order, inventory, and idempotency operations consistent.

## Current Development Focus

The current milestone focuses on observability validation, failure-oriented testing, and documentation completion.

Future work will explore distributed tracing, Redis caching, Kafka-based event processing, gRPC, and deployment infrastructure as their requirements are introduced.

## Local Development

For local configuration, copy `.env.example` to `.env` and follow the [local development setup guide](docs/development/local-setup.md#configure-the-environment).

`.env` is ignored by Git. Production and CI environments can supply configuration through environment variables directly.

For running the local Prometheus and Grafana monitoring stack, see the [observability development guide](docs/development/observability.md).

Run the test suite from the repository root:

```bash
go test ./...
```

Run the race detector:

```bash
go test -race ./...
```

Run static analysis:

```bash
go vet ./...
```

The project is under active development and is not yet production-ready.

## Engineering Principles

- Correctness before optimization.
- Simplicity before unnecessary abstraction.
- Explicit error handling.
- Safe concurrency and data consistency.
- Automated testing for important behavior.
- Clear documentation and deliberate Git history.

## Learning Focus

This project is intended to develop practical backend engineering skills through implementation, testing, debugging, and architectural reasoning.
