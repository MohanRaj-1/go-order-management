# Go Order Management — Requirements

## 1. Purpose

Build a Go-based order management backend to develop practical skills in backend engineering, database consistency, concurrency, resilience, and distributed systems.

The initial implementation will use a modular monolith backed by PostgreSQL.

## 2. Scope

The initial system is implemented as a modular monolith backed by PostgreSQL.

The implemented scope includes:

- Customer registration and lookup.
- Product creation and retrieval.
- Product inventory retrieval and physical-quantity adjustment.
- Reserving and releasing inventory.
- Creating orders containing one or more items.
- Retrieving individual orders.
- Listing a customer's orders with pagination.
- Managing order status transitions.
- Preventing inventory from becoming negative or being oversold.
- Coordinating order persistence and inventory reservations within database transactions.
- Handling failures without leaving inconsistent order and inventory data.

Payment processing, shipping, and the use of real customer data are outside the current scope.

## 3. Core Domain Concepts

### Customer

Represents a customer who can place orders.

Initial attributes include:

- Customer ID
- Customer information
- Creation and update timestamps

### Product

Represents an item available for purchase.

Initial attributes include:

- Product ID
- Name
- Price
- Product status

### Inventory

Tracks the stock associated with a product.

Initial attributes include:

- Inventory ID
- Product ID
- Physical quantity
- Reserved quantity
- Available quantity, derived as physical quantity minus reserved quantity

### Order

Represents a customer's request to purchase products.

Initial attributes include:

- Order ID
- Customer ID
- Order items
- Order status
- Total amount
- Creation and update timestamps

### Order Item

Represents a product and quantity within an order.

Initial attributes include:

- Order item ID
- Product ID
- Quantity
- Unit price at the time of ordering

The unit-price snapshot preserves the price used when the order was created, even if the product's current price changes later.

## 4. Functional Requirements

### Customer Management

- Register a customer.
- Retrieve a customer by ID.
- Return a meaningful error for an unknown customer.

### Product Management

- Create a product.
- Retrieve a product by ID.
- Reject invalid product data.
- Return a meaningful error for an unknown product.

### Inventory Management

- Retrieve inventory for a product.
- Adjust physical inventory quantity.
- Reserve available inventory.
- Release previously reserved inventory.
- Maintain the invariant that reserved quantity cannot exceed physical quantity.
- Reject inventory operations that would violate quantity invariants.

### Order Creation

- Accept one or more order items.
- Require a valid customer ID.
- Require valid product IDs and positive integer quantities.
- Reject requests that contain no items or invalid quantities.
- Combine duplicate product entries and validate the aggregated quantity.
- Verify that requested products exist and are active.
- Capture product prices as order-item price snapshots.
- Calculate and persist the order total.
- Reserve sufficient inventory.
- Persist the order and its items.
- Coordinate inventory reservation and order persistence within one database transaction.

### Order Retrieval and Listing

- Retrieve an order by ID.
- Return its items, status, total amount, and relevant timestamps.
- List a customer's orders with pagination.
- Return a meaningful error when the order or customer does not exist.

### Order Status Management

- Support the following statuses: PENDING, CONFIRMED, CANCELLED, and FULFILLED.
- Allow PENDING orders to transition to CONFIRMED or CANCELLED.
- Allow CONFIRMED orders to transition to CANCELLED or FULFILLED.
- Reject transitions from CANCELLED or FULFILLED to another status.
- Reject transitions to the current status.
- Release reserved inventory when an order is cancelled.
- Coordinate inventory release and order status updates within one transaction.

## 5. Inventory and Data Consistency

- Available inventory must be calculated as physical quantity minus reserved quantity.
- Reserved quantity must never exceed physical quantity.
- Concurrent requests must not reserve more stock than is available.
- Inventory reservation and order persistence must participate in the same database transaction.
- If order persistence fails, the inventory reservation must be rolled back.
- Order cancellation and inventory release must participate in the same database transaction.
- Database constraints and atomic conditional operations must protect critical data invariants.
- Inventory mutations involving multiple products must follow a deterministic product-ID ordering to reduce deadlock risk.
- Order items must preserve the unit price captured during order creation.
- Order totals must be calculated from the persisted order-item price snapshots and quantities.

## 6. Failure Handling

- Invalid requests must be rejected.
- Inactive products cannot be included in newly created orders.
- Insufficient inventory must result in a clear rejection.
- Database failures must not leave partially committed order and inventory changes.
- Invalid order status transitions must be rejected.
- Internal error details must not be exposed in HTTP responses.
- Errors must be handled explicitly and returned using appropriate API responses.

Automatic retry policies and handling of uncertain transaction outcomes remain future considerations.

## 7. Idempotency

Order creation does not currently implement idempotency keys.

Consequently, repeated requests representing the same logical operation are not guaranteed to return an earlier result or avoid duplicate orders.

Future idempotency support may include:

- Client-supplied idempotency keys.
- Database-enforced key uniqueness.
- Safe coordination of key registration, order creation, and inventory reservation.
- Explicit handling when the same key is reused with a different request payload.
- Returning the previously recorded result for completed operations.

The persistence model, concurrent request handling, retry behavior, and retention policy will be defined before implementation.

## 8. Initial Non-Functional Requirements

- Maintainable Go code with clear package responsibilities.
- Safe behavior under concurrent requests.
- Explicit request validation and error handling.
- Database transactions for operations requiring atomicity.
- Automated unit and integration tests for critical behavior.
- Concurrency tests for inventory and order operations.
- Structured logging and useful operational diagnostics.
- Documentation of important design decisions and trade-offs.

Performance targets and service-level objectives will be defined after baseline measurements.

## 9. Acceptance Criteria

The implemented system will be considered correct when:

- Customers can be registered and retrieved.
- Products can be created and retrieved.
- Inventory can be retrieved and adjusted while preserving quantity invariants.
- Valid orders can be created and retrieved.
- Customer orders can be listed with pagination.
- Invalid requests are rejected.
- Inactive products cannot be ordered.
- Insufficient inventory prevents order creation.
- Concurrent orders cannot oversell inventory.
- Failed order persistence does not leave an unintended inventory reservation.
- Order-item price snapshots and total amounts remain consistent.
- Allowed order status transitions succeed and invalid transitions are rejected.
- Cancelling an order releases its reserved inventory atomically.
- Tests verify important success, failure, rollback, and concurrency scenarios.

Idempotent request handling is not part of the current acceptance criteria.

## 10. Open Design Questions

The following decisions remain open:

- Idempotency-key persistence and request deduplication.
- Authentication and authorization.
- Observability and performance targets.
- Payment processing and integration.
- Shipping and delivery management.
- Physical inventory deduction during fulfillment.
- Whether separate services are justified as the system evolves.

These decisions will be refined when the corresponding requirements are introduced.
