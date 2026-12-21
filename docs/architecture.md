# Go Order Management — Architecture

## 1. Overview

The application is a modular monolith written in Go, backed by PostgreSQL.

It separates HTTP transport, application and domain logic, persistence, and application startup into cohesive packages with defined responsibilities.

The architecture aims to remain understandable, testable, and extensible without introducing unnecessary complexity.

## 2. Architectural Style

The application uses a modular monolith.

- The application runs as one deployable unit.
- Modules have clearly defined responsibilities.
- Modules communicate through Go functions and interfaces where appropriate.
- Separate services will be considered only when a concrete requirement justifies them.

## 3. Project Structure

```text
cmd/
  api/
    main.go

internal/
  config/
  customer/
  database/
  http/
  inventory/
  logger/
  order/
  product/

migrations/
docs/
```

## 4. Package Responsibilities

### cmd/api

- Load application configuration.
- Initialize infrastructure dependencies.
- Construct application services and HTTP handlers.
- Compose HTTP middleware and register application routes.
- Bind the HTTP listener and coordinate server startup.
- Handle graceful shutdown and force-close connections if graceful shutdown fails.

### internal/http

- Generate request IDs and propagate them through request contexts.
- Log HTTP request completion with structured attributes.
- Provide liveness and database readiness handlers.
- Decode and validate request formats.
- Call application-level operations.
- Translate application results and errors into HTTP responses.

HTTP handlers should not own order business rules or independently coordinate inventory and order SQL operations.

### internal/customer

Owns customer registration and lookup, including input validation and persistence through a repository interface. The PostgreSQL implementation stores and retrieves customers, while the service defines the rules callers rely on. See the [customer module guide](technical/customer-module.md).

### internal/order

- Owns the order domain model, validation, and business rules.
- Defines the order repository contract.
- Implements order persistence through PostgreSQL.
- Coordinates order creation, including customer and product validation.
- Captures product prices as order-item price snapshots.
- Coordinates inventory reservations during order creation.
- Calculates and persists order totals.
- Manages order status transitions.
- Releases reserved inventory when an order is cancelled.
- Supports order retrieval and paginated customer order listing.
- Coordinates transactional operations using the shared transaction manager.
- Uses deterministic product-ID ordering when performing multiple inventory mutations to reduce deadlock risk.

### internal/product

- Owns the product domain model and input validation.
- Defines the product repository contract.
- Implements product persistence through PostgreSQL.
- Coordinates product creation and initial inventory creation within a single database transaction.

### internal/inventory

- Defines the inventory domain model and repository contract.
- Implements inventory persistence through PostgreSQL.
- Provides operations for retrieving inventory, adjusting physical
  quantity, reserving stock, and releasing reservations.
- Creates the initial inventory record when requested by the Product
  service as part of product creation.
- Uses conditional database updates to protect inventory quantity
  invariants during concurrent operations.
- Relies on database constraints to enforce inventory quantity and
  product relationship invariants.

### internal/database

- Establishes and configures PostgreSQL connectivity.
- Configures the database connection pool.
- Defines the shared DBTX interface for database operations.
- Provides transaction management through TransactionManager.
- Keeps transaction infrastructure independent of module-specific business rules.

## 5. Request Flow: Create an Order

Order creation coordinates customer validation, product validation, inventory reservation, and order persistence within a single database transaction.

The workflow is:

1. The HTTP handler receives an order-creation request.
2. The handler decodes the request, rejects invalid JSON, and converts request items into domain inputs.
3. The order service validates the customer ID and normalizes order items.
4. Duplicate product entries are combined, and quantity overflow is checked.
5. The transaction manager begins a database transaction.
6. The customer is verified to exist.
7. Each requested product is retrieved and validated as active.
8. The current product price is captured as the order item's unit-price snapshot.
9. The order total is calculated with overflow protection.
10. Inventory is reserved for every requested product using the same transaction.
11. The order and its items are persisted using the same transaction.
12. The transaction commits only if all operations succeed.
13. If an operation fails, the transaction is rolled back.
14. The handler returns the appropriate HTTP response.

Inventory reservations and order persistence participate in the same transaction. This prevents a failed order creation from leaving stock reserved without a corresponding order.

Inventory mutations are processed in ascending product-ID order. This provides a consistent ordering when an operation involves multiple products and helps reduce deadlock risk.

Atomic conditional inventory updates protect available-stock invariants during concurrent reservations.

## 6. Persistence and Transaction Boundaries

The application uses PostgreSQL through Go's `database/sql` package and the pgx standard-library adapter.

Repositories depend on the `database.DBTX` interface, which is implemented by both `*sql.DB` and `*sql.Tx`. This allows repository operations to execute through either the connection pool or an existing transaction.

The application service coordinates the business operation, while the transaction manager owns transaction lifecycle management.

Product creation demonstrates this approach:

1. The product service validates the product input.
2. The transaction manager begins a database transaction.
3. The product repository creates the product.
4. The inventory repository creates its initial inventory record using the same transaction.
5. The transaction commits only when both operations succeed.
6. If either operation fails, the transaction is rolled back.

Order creation applies the same transaction-management principle:

1. The order service starts a transaction through the transaction manager.
2. Customer and product repositories use the transaction to validate the requested entities.
3. The inventory repository reserves stock using the same transaction.
4. The order repository persists the order and its items using the same transaction.
5. The transaction commits only when all operations succeed.
6. Any failure causes the participating database operations to roll back.

The order service also uses the transaction manager when updating order status.

For status updates, the order repository retrieves the order using `SELECT ... FOR UPDATE` within the transaction. This locks the order row while the service validates the transition and performs the update.

When cancelling an order, the service releases the reserved quantities for its items before updating the order status. Both operations use the same transaction, ensuring that a failure does not leave the order status and inventory reservations inconsistent.

When multiple inventory rows must be mutated, the service processes them in ascending product-ID order to reduce deadlock risk.

The transaction manager owns transaction lifecycle management but does not contain module-specific business rules.

## 7. Error Handling and Idempotency

- Invalid requests must be rejected clearly.
- Insufficient inventory must not create an order.
- Inactive products cannot be included in newly created orders.
- Database failures must not leave partially committed order data or inventory reservations.
- Invalid order status transitions must be rejected.
- Order cancellation and inventory reservation release must succeed or fail together.
- Internal error details must not be exposed in HTTP responses.

### Order Creation Idempotency

Order creation supports idempotent requests through the `Idempotency-Key` HTTP header.

- Keys are scoped to the customer.
- The service generates a fingerprint from the normalized request.
- Repeating the same key and normalized payload within the retention period returns the original order in its current state.
- Reusing an unexpired key with a different normalized payload returns `409 Conflict`.
- Successful idempotency records are retained for 24 hours.
- Failed order creation rolls back the idempotency claim together with the order and inventory changes.

The idempotency claim, order, order items, and inventory reservations share a PostgreSQL transaction.

## 8. Testing Strategy

### Unit tests

Test business behavior independently using fakes or other controlled
dependencies.

### Integration tests

Verify PostgreSQL queries, constraints, transactions, and persistence
behavior against a real database.

### Concurrency tests

Verify that simultaneous inventory operations cannot reserve more
stock than is available.

Order service tests cover concurrent cancellation and verify the product-ID sorting used before inventory mutations. Inventory repository tests verify that concurrent reservations cannot oversell available stock.

### Failure tests

Verify transaction rollback behavior and relevant error paths.

Idempotency tests verify claim rollback when order creation fails.

## 9. HTTP Reliability and Observability

### Request Identification

The HTTP middleware generates a request ID for every incoming request. It stores the ID in the request context, returns it in the `X-Request-ID` response header, and makes it available to the logging middleware for request-to-log correlation. The middleware generates its own ID even when the client supplies one.

### Request Logging

The logging middleware records the request ID, HTTP method, URL path, response status code, and duration in milliseconds for each completed request. The logged path excludes the query string.

Responses with status codes of 500 or higher are logged at `ERROR` level. Other completed responses are logged at `INFO` level.

### Health and Readiness

- `GET /health` checks HTTP server liveness independently of PostgreSQL.
- `GET /ready` checks PostgreSQL connectivity with a two-second timeout and returns `503 Service Unavailable` if the check fails.

### HTTP Server Lifecycle

The application registers its shutdown signal handler before starting the server. It binds the HTTP listener synchronously before starting the serving goroutine, so bind failures such as an address already in use surface immediately.

When shutdown is requested, the server stops accepting new connections and allows active requests to finish within the configured shutdown timeout. If graceful shutdown fails, including when the timeout expires, the application attempts to force-close active connections and returns the shutdown error. It explicitly closes the listener and waits for the serving goroutine to finish.

## 10. Architectural Principles

- Keep responsibilities cohesive and boundaries clear.
- Prefer simple designs over unnecessary abstractions.
- Keep transport-specific concerns separate from business operations.
- Protect critical invariants at the database level where appropriate.
- Make failures and cancellation behavior explicit.
- Use tests to verify correctness rather than relying on assumptions.
- Introduce new infrastructure or separate services only when justified.

## 11. Open Design Decisions

The following decisions remain open:

- Authentication and authorization.
- Metrics and distributed tracing.
- Performance targets and measurement strategy.
- Payment processing and integration.
- Shipping and delivery management.
- Inventory deduction and fulfillment workflow.

These decisions will be refined when the corresponding requirements are introduced.
