# Go Order Management — Project Roadmap

## Project Overview

**Repository:** `go-order-management`

**Language:** Go

**Database:** PostgreSQL

**Project type:** Backend engineering and distributed-systems learning project

**Target duration:** 8 weeks, adjusted according to learning and implementation progress

## Current Project State

The following core modules have been implemented and merged into main:

- Customer
- Product
- Inventory
- Order

The system supports transactional order creation, inventory reservation,
order retrieval, customer order listing, and order status management.

The current focus is documentation alignment and further hardening
of the implemented system.

Future work includes idempotency, expanded observability, performance
analysis, infrastructure, and deployment.

## Goal

Build a maintainable order management backend while developing practical skills in API design, database engineering, concurrency, resilience, testing, observability, and system design.

## Scope

- REST API design and request validation
- Clean, maintainable Go architecture
- PostgreSQL persistence, migrations, and transactions
- Inventory consistency under concurrent requests
- Contexts, deadlines, cancellation, and bounded retries
- Idempotency and failure handling
- Service-to-service communication where justified
- Automated testing, logging, metrics, and performance analysis
- Documentation and a versioned release

## Eight-Week Plan

| Phase | Focus | Status |
|---|---|---|
| 1 | Requirements and architecture | Complete |
| 2 | PostgreSQL and persistence | Complete |
| 3 | Concurrency and consistency | Complete |
| 4 | Resilience and failure handling | In progress |
| 5 | Service boundaries and communication | Planned |
| 6 | Testing and observability | In progress |
| 7 | Performance and system design | Planned |
| 8 | Hardening and release | Planned |

### Week 1 — Requirements and Architecture

Established the modular monolith architecture, domain and package boundaries, API contracts, project structure, and development conventions.

### Week 2 — PostgreSQL and Persistence

Implemented the PostgreSQL schema, migrations, and persistence for Customer, Product, Inventory, and Order. Shared transaction management supports atomic order creation and cancellation.

### Week 3 — Concurrency and Consistency

Implemented atomic conditional inventory updates, deterministic product-ID ordering for multi-product inventory mutations, and order row locking for status updates. Concurrency tests cover simultaneous inventory reservations and concurrent cancellation attempts on the same order.

### Week 4 — Resilience and Failure Handling

Review context propagation, deadlines, cancellation, and failure handling across HTTP and database operations. Bounded retry policies, idempotency keys, and handling of uncertain transaction outcomes remain future work.

### Week 5 — Service Boundaries and Communication

Evaluate module boundaries and identify use cases that justify service-to-service communication. Consider HTTP or gRPC if a separate service is warranted. Evaluate Redis and Kafka later against concrete caching or event-streaming needs.

### Week 6 — Testing and Observability

Build on the existing unit, integration, and concurrency tests, structured logging, and API, architecture, and requirements documentation. Close coverage gaps, use Go's race detector and static analysis where applicable, and improve metrics and operational diagnostics.

### Week 7 — Performance and System Design

Benchmark critical operations, investigate bottlenecks, and document architectural trade-offs.

### Week 8 — Hardening and Release

Review the codebase and documentation, run release validation, and prepare a versioned release. Assess deployment readiness, add Docker packaging and CI/CD, and evaluate Kubernetes and AWS when deployment requirements justify them.

## Non-Goals

- Starting with microservices.
- Adding infrastructure or dependencies without a clear requirement.
- Implementing real payment processing.
- Using real customer data.

Technology choices will be driven by the project's requirements and learning objectives. Any proposed addition must have a clear purpose and justify its complexity.

## Completion Criteria

- The core API works and is backed by PostgreSQL.
- Inventory and order operations preserve data consistency.
- Important failure paths are tested.
- Concurrency, transactions, and resilience decisions can be explained.
- The project includes useful tests, documentation, and setup instructions.
- The repository has a clean Git history and a documented release.

## Progress Tracking

Phase statuses reflect the current implementation progress. Completed milestones and changes to scope or sequencing will be recorded as the project develops.
