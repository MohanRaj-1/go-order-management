# HTTP Server

## Overview

The application uses Go's standard `net/http` package to accept HTTP requests and dispatch them to registered handlers. [`cmd/api/main.go`](../../cmd/api/main.go) manages server initialization and lifecycle, while [`cmd/api/router.go`](../../cmd/api/router.go) registers routes.

The current router uses Go's `http.ServeMux` and registers the application's liveness, readiness, Customer, Product, Inventory, and Order handlers. The application manages server startup, failure handling, graceful shutdown, and database resource cleanup.

## Server Configuration

The `run()` function creates an `http.Server` after loading and validating application configuration and establishing database connectivity. Its listen address comes from `HTTP_ADDR`, and its request handler is the router returned by `newRouter()`.

The server receives the following settings from the configuration package:

| Server field | Configuration field | Purpose |
| --- | --- | --- |
| `Addr` | `HTTPAddr` | Address on which the server listens |
| `Handler` | Router returned by `newRouter()` | Dispatches requests to registered handlers |
| `ReadHeaderTimeout` | `HTTPReadHeaderTimeout` | Limits the time allowed to read request headers |
| `ReadTimeout` | `HTTPReadTimeout` | Limits the time allowed to read the entire request, including its body |
| `WriteTimeout` | `HTTPWriteTimeout` | Limits the time allowed to write the response |
| `IdleTimeout` | `HTTPIdleTimeout` | Limits the wait for another request on a keep-alive connection |

`HTTP_SHUTDOWN_TIMEOUT` sets the deadline for graceful shutdown separately from the request and connection timeouts above. Environment variables, defaults, and local configuration instructions are documented in the [local development setup guide](../development/local-setup.md#environment-variables).

## Routing

`newRouter()` creates an `http.ServeMux` and registers method-qualified patterns for the following operations.

- Health check at `GET /health`
- Database readiness check at `GET /ready`
- Customer registration and retrieval by ID
- Product creation and retrieval by ID
- Inventory retrieval, physical quantity adjustments, stock reservations, and releases
- Order creation, retrieval by ID, listing by customer, and status updates

See the [API guide](../api.md) for endpoint paths and request and response formats.

The router is wrapped by the request ID and request-logging middleware
before being assigned to `http.Server.Handler`. See the
[logging guide](logging.md#http-request-logging) for details.

Requests for unregistered paths receive the standard `404 Not Found` response. Go's method-aware routing matches `HEAD` requests to the `GET /health` and `GET /ready` patterns. Other methods for those paths receive `405 Method Not Allowed`.

## Server Lifecycle

### Startup

`main()` calls `run()`, which loads an optional local `.env` file before parsing configuration and initializing the application logger. Existing environment variables take precedence over file values; local configuration details are documented in the [setup guide](../development/local-setup.md#configure-the-environment). Database initialization uses a separate five-second context, and a failure returns before the HTTP server starts.

After creating the router and server, `run()` registers shutdown signals using `signal.NotifyContext()` and calls `serveHTTP()`. If the signal context is already canceled, `serveHTTP()` returns the context error before binding the listener.

`serveHTTP()` binds the HTTP listener synchronously using `net.Listen()`. A bind failure, such as an address already in use, returns immediately. Once the listener is bound, the serving goroutine logs `Starting HTTP server` with the configured address and calls `server.Serve(listener)`.

### Runtime Error Handling

The serving goroutine sends the result of `server.Serve()` through a buffered channel. `serveHTTP()` waits for either that result or cancellation of the signal context.

The application treats `http.ErrServerClosed` as an expected result of closing the server. It logs unexpected serving errors and preserves them for return from `run()`. Both a server result and a termination signal lead to the shutdown sequence.

If `run()` returns an error, `main()` logs the application failure and exits with status `1`.

### Graceful Shutdown

`signal.NotifyContext()` creates `signalCtx`, which is canceled when the application receives `os.Interrupt` or `SIGTERM`. When that context is canceled, the application logs the shutdown signal and begins shutdown.

The shutdown context is created from `context.Background()` with the configured `HTTPShutdownTimeout`. Using a fresh context gives shutdown its own deadline even though the signal context has already been canceled.

The application calls `server.Shutdown(shutdownCtx)` to stop accepting connections, close idle connections, and allow active requests to finish within the deadline. If shutdown returns an error, including a deadline expiration, the application logs the error and calls `server.Close()` to force connections closed. Forced closure closes active connections, so clients may experience interrupted requests. Handlers that do not observe request cancellation may continue running.

Before returning, `serveHTTP()` explicitly closes the listener, waits for the serving goroutine's result if needed, and logs that the HTTP server has stopped. It preserves server and shutdown errors together using `errors.Join()` when both occur. A graceful shutdown timeout remains an error even if forced closure succeeds.

The deferred database cleanup runs as `run()` returns. A database close failure is logged and included in the returned error.

## Health and Readiness

### Liveness

`GET /health` returns `200 OK` and the response body `OK` followed by a newline. It checks whether the HTTP handler can respond independently of PostgreSQL or other dependencies.

```cmd
curl http://localhost:8080/health
```

Expected body:

```text
OK
```

### Readiness

`GET /ready` checks PostgreSQL connectivity through `PingContext()` using a two-second timeout derived from the request context.

- A successful check returns `200 OK` and the response body `READY` followed by a newline.
- A failed or timed-out check returns `503 Service Unavailable` with a generic response that omits internal database details.

The application can remain live while temporarily unable to serve requests that require PostgreSQL.

## Testing

The router tests in [`cmd/api/router_test.go`](../../cmd/api/router_test.go) use `net/http/httptest` to send requests through the mux. They verify the health response, the `404 Not Found` response for an unregistered path, and routing to Customer, Product, and Inventory handlers. The Order smoke test verifies that an invalid order ID reaches the retrieval handler and returns `400 Bad Request`.

The Customer, Product, Inventory, and Order handler tests in [`internal/http`](../../internal/http) verify request validation, response behavior, and error mapping for each module.

The readiness handler tests cover successful database checks, database failures, timeout behavior, and recovery after a failed check. Router tests verify registration of the readiness route.

The lifecycle tests exercise listener startup failures, graceful shutdown, forced shutdown after a timeout, and an already-canceled signal context. They use local TCP listeners and require no external service. [Lifecycle tests](../../cmd/api/main_test.go)

Run the router and server lifecycle tests from the repository root:

```cmd
go test ./cmd/api -count=1 -v
```

The router tests run in memory without starting a network listener or initializing the database. To include the module handler tests as part of the full suite, run:

```cmd
go test ./...
```

## Current Limitations

- The application serves plain HTTP. TLS is outside the application configuration.
- Authentication and authorization are outside the current implementation.
- The readiness check covers PostgreSQL connectivity only.
- Application metrics and distributed tracing are outside the current implementation.
- Forced shutdown can interrupt active client requests. Handlers that ignore request cancellation may continue running.
