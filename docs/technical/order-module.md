## 10. Order Retrieval and Pagination

The Order module supports retrieving an individual order and listing orders associated with a customer.

### 10.1 Retrieve an Order

The `GetOrder` service method retrieves an order by its ID.

The PostgreSQL repository:

- Retrieves the order record.
- Retrieves its associated order items.
- Returns the complete order, including its item details.

Order items are retrieved in their persisted ID order to provide deterministic results.

If the requested order does not exist, the service returns the corresponding not-found error.

### 10.2 List Customer Orders

The `ListCustomerOrders` service method retrieves a paginated list of order summaries for a customer.

Before querying the order listing, the service verifies that the customer exists.

The PostgreSQL repository performs the listing using:

- A total-count query.
- A paginated query using `LIMIT` and `OFFSET`.
- An ordering of `created_at DESC, id DESC`.

The secondary ordering by order ID ensures deterministic ordering when multiple orders have the same creation timestamp.

The listing returns order summaries rather than complete order records. This avoids retrieving all order-item details when only summary information is required.

The `item_count` field counts distinct product lines. For example, an order with three units of one product and two units of another has an `item_count` of `2`.

The response includes:

- The current page of order summaries.
- The total number of matching orders.
- The requested page size.
- The requested offset.

An empty result is returned as an empty collection rather than a null value.

## 11. HTTP Integration

The Order module exposes its operations through handlers in `internal/http`.

The handlers depend on the `OrderService` interface rather than directly accessing PostgreSQL repositories.

### 11.1 Available Endpoints

| Method  | Endpoint                         | Description                | Success Status   |
| ------- | -------------------------------- | -------------------------- | ---------------- |
| `POST`  | `/orders`                        | Creates an order or replays an existing idempotent request. | `201 Created` / `200 OK` |
| `GET`   | `/orders/{id}`                   | Retrieves an order by ID.  | `200 OK`         |
| `GET`   | `/customers/{customerID}/orders` | Lists a customer's orders. | `200 OK`         |
| `PATCH` | `/orders/{id}/status`            | Updates an order's status. | `204 No Content` |

### 11.2 Request and Response Handling

The HTTP handlers:

- Decode incoming JSON requests.
- Reject unknown JSON fields.
- Reject malformed requests and multiple JSON values.
- Enforce the configured request-body size limit.
- Validate path parameters and pagination query parameters.
- Convert request DTOs into domain inputs.
- Convert domain results into response DTOs.
- Map domain and dependency errors to HTTP responses.

The Create Order and Update Order Status endpoints use strict JSON decoding.

The Create Order handler requires the `Idempotency-Key` header. It rejects empty or whitespace-only keys and keys longer than 255 bytes. It passes the key to the service layer and returns `201 Created` for a new order or `200 OK` for a replay.

The List Customer Orders endpoint accepts `limit` and `offset` query parameters, applying the configured defaults when they are omitted.

The order creation and retrieval endpoints return complete order representations, including their items.

The customer order listing endpoint returns order summaries.

The status update endpoint returns `204 No Content` after a successful update.

### 11.3 Idempotent Order Creation

#### Request Fingerprinting

The Order service generates a SHA-256 fingerprint for each order creation request from the customer ID and each product ID with its requested quantity.

Before hashing, the service combines quantities for duplicate product entries. It then sorts a copy of the normalized items by product ID to produce a canonical representation while preserving the order in which items are persisted.

Requests with the same customer ID and the same quantity for each product produce the same fingerprint, regardless of item order or how quantities are split across duplicate entries.

The fingerprint excludes product prices and available inventory quantities because these are server-side values evaluated during order creation rather than part of the client's requested order.

#### Idempotency Claim and Replay

The idempotency repository manages claims by customer ID and idempotency key. A PostgreSQL unique constraint on `(customer_id, idempotency_key)` allows one claim record per pair.

1. The repository attempts to insert a new idempotency claim.
2. If it acquires the claim, the service proceeds with order creation.
3. If the key already exists for that customer, the repository locks and inspects the existing record using `SELECT ... FOR UPDATE`.
4. If the existing claim is unexpired and the fingerprint matches, the service retrieves the associated order and returns it without creating another order or reserving inventory again.
5. If the existing claim is unexpired and the fingerprints differ, the service returns `ErrIdempotencyKeyConflict`.

A replay returns the original order in its current state. For example, if the order has since been confirmed or cancelled, the replay returns that updated status.

For concurrent requests using the same customer ID and key, the unique constraint coordinates competing inserts and the row lock serializes inspection of the existing claim. Once the first request commits, another request uses the completed claim to replay the order or report a conflict.

If the first request rolls back, its claim also rolls back. A competing request can then acquire the key and proceed with order creation.

#### Expiration and Key Reuse

Idempotency records have a 24-hour retention period. The repository sets the expiration timestamp when it acquires a new claim or reclaims an expired one. When the claim is completed, the repository resets the creation timestamp and sets the expiration timestamp to 24 hours ahead, immediately before the transaction commits. Replays leave both timestamps unchanged.

When a request uses an expired key, the repository locks the existing record and reclaims it by replacing the stored request fingerprint, clearing the previous order ID, resetting the creation timestamp, and setting a new expiration timestamp 24 hours ahead.

The service can then use the reclaimed key to create a new order. Expired records stay in the database until a request for the same customer and key reclaims them. Reclamation runs on demand.

#### Transactional Consistency

The idempotency claim and order creation share a single PostgreSQL transaction.

For a newly acquired or reclaimed idempotency key, the transaction includes the following operations.

- Acquiring or reclaiming the idempotency claim.
- Validating products and capturing their prices.
- Reserving inventory.
- Persisting the order and its items.
- Completing the idempotency claim by associating it with the created order.

The transaction commits only after all operations succeed. If any operation fails, the transaction rolls back the claim changes, order and item writes, and inventory reservations made by that request.

Other requests can observe the completed claim and its associated order only after both have committed.

### 11.4 Monetary Representation in HTTP Responses

Monetary values in Order responses are represented as integer paise.

For example, a value of `7500000` represents ₹75,000.00.

The API does not use floating-point values for order monetary amounts.

## 12. Error Handling

The Order module defines domain-specific errors and uses errors from the Customer, Product, and Inventory modules where appropriate.

The HTTP layer maps these errors to suitable status codes.

| Condition                     |                 HTTP Status |
| ----------------------------- | --------------------------: |
| Invalid order ID              |           `400 Bad Request` |
| Invalid customer ID           |           `400 Bad Request` |
| Invalid pagination parameters |           `400 Bad Request` |
| Empty order                   |           `400 Bad Request` |
| Invalid product ID            |           `400 Bad Request` |
| Invalid item quantity         |           `400 Bad Request` |
| Combined quantity overflow    |           `400 Bad Request` |
| Order total overflow          |           `400 Bad Request` |
| Invalid order status          |           `400 Bad Request` |
| Missing or invalid idempotency key |       `400 Bad Request` |
| Order not found               |             `404 Not Found` |
| Customer not found            |             `404 Not Found` |
| Product not found             |             `404 Not Found` |
| Inactive product              |              `409 Conflict` |
| Insufficient available stock  |              `409 Conflict` |
| Invalid status transition     |              `409 Conflict` |
| Idempotency key reused with a different request | `409 Conflict` |
| Request body too large        |     `413 Content Too Large` |
| Unexpected internal error     | `500 Internal Server Error` |

The HTTP layer returns generic error messages for unexpected internal failures.

Database errors and internal diagnostic details are not exposed to API clients.

## 13. Testing Strategy

The Order module is tested at multiple levels to verify business rules, persistence behavior, transactional consistency, concurrency, and HTTP integration.

### 13.1 Domain and Service Tests

Service tests cover:

- Successful order creation.
- Idempotent order creation and replay.
- Idempotency key conflicts when the request payload differs.
- Idempotency claim rollback when order creation fails.
- Replays returning the order's current state.
- Invalid customer and product inputs.
- Missing customers and products.
- Inactive products.
- Insufficient inventory.
- Duplicate product normalization.
- Price snapshot preservation.
- Line-amount and order-total overflow.
- Order retrieval.
- Customer order listing and pagination.
- Valid and invalid status transitions.
- Inventory release during cancellation.
- Rollback when inventory release fails.

### 13.2 Repository Tests

PostgreSQL repository tests cover:

- Creating and completing new idempotency claims.
- Recognizing existing claims with matching request fingerprints.
- Rejecting claims with different request fingerprints.
- Reclaiming expired idempotency keys.
- Rolling back uncommitted claims.
- Handling concurrent requests using the same idempotency key.
- Rejecting completion when the claim does not exist or is already completed.
- Ensuring the associated order belongs to the customer.
- Order and order-item persistence.
- Rollback when order-item insertion fails.
- Retrieving orders and their items.
- Retrieving an order with `SELECT ... FOR UPDATE`.
- Missing orders.
- Customer order listing and pagination.
- Deterministic listing order.
- Status updates.
- Cancelled database contexts.

### 13.3 Concurrency Tests

Concurrency tests verify important consistency guarantees.

The Order service includes a concurrent cancellation test in which two goroutines attempt to cancel the same order.

The test verifies that:

- Exactly one cancellation succeeds.
- The other attempt receives an invalid status transition error.
- The final order status is `CANCELLED`.
- Inventory reservations are released only once.

The idempotency repository also includes concurrent claim tests. When requests compete for the same customer ID and idempotency key, one acquires the claim and the other can use the completed claim after the first transaction commits. A separate test verifies that a competing request can acquire the claim when the first transaction rolls back.

The Inventory module separately tests concurrent reservations to verify that available stock cannot be oversold.

### 13.4 HTTP Handler Tests

HTTP handler tests cover:

- Missing, whitespace-only, and oversized idempotency keys.
- Preservation of the exact idempotency key.
- `201 Created` responses for new orders.
- `200 OK` responses for idempotent replays.
- `409 Conflict` responses when an idempotency key is reused with a different request.
- Request decoding and validation.
- Unknown JSON fields and multiple JSON values.
- Request-body size limits.
- Path parameter validation.
- Pagination query parameters.
- Successful responses and response structures.
- Empty collections represented as JSON arrays.
- Domain error mapping.
- Unexpected error handling without leaking internal details.

Router tests verify that the Order routes are registered and reachable through the application's HTTP router.

### 13.5 Test Execution

The project uses Go's standard testing tools.

The complete test suite can be executed with:

```bash
go test ./...
```

Race detection can be executed with:

```bash
go test -race ./...
```

Static analysis can be executed with:

```bash
go vet ./...
```
