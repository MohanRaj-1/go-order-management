# Logging

## Overview

The application uses structured logging to record lifecycle events and failures with contextual fields that can be processed without extracting values from message text. Logging is provided by Go's standard `log/slog` package, with logger construction implemented in [`internal/logger/logger.go`](../../internal/logger/logger.go).

`logger.New()` accepts an output destination and minimum logging level and returns a `*slog.Logger` configured to write JSON records. During startup, `run()` in `cmd/api/main.go` calls this constructor with `os.Stdout` and `cfg.LogLevel`, then uses the returned logger for application lifecycle messages.

## Logger Initialization

`logger.New()` creates a handler with `slog.NewJSONHandler()`, passing the supplied output writer and a `slog.HandlerOptions` value. The options set `Level` to the supplied minimum level, so the handler filters out records below that threshold.

Accepting an `io.Writer` keeps the constructor independent of a specific output destination: the application can use standard output, while tests can capture records in a `bytes.Buffer`. Other destinations can be supplied through the same interface without changing the constructor. Finally, `slog.New(handler)` connects the handler to the returned logger, which uses it to process and write log records.

## Log Format and Structured Fields

The JSON handler writes each record as a single JSON object on its own line, with standard fields for `time`, `level`, and `msg`. The timestamp is generated when the logging call creates the record, and the level is represented as text such as `INFO` or `ERROR`.

Additional attributes are passed as key-value pairs after the message, as in `appLogger.Info("Starting HTTP server", "address", server.Addr)`. Strings, numbers, and booleans retain their corresponding JSON representations, while error attributes used by the application are serialized as their error-message strings rather than stack traces. The constructor configures only the minimum level; it does not customize timestamp, level, or attribute formatting, and it does not enable source-location fields.

For example, the server startup call produces a record like the following, shown with an illustrative timestamp:

```json
{"time":"2026-11-03T08:00:00Z","level":"INFO","msg":"Starting HTTP server","address":":8080"}
```

## Log Levels

The application accepts `DEBUG`, `INFO`, `WARN`, and `ERROR` through `LOG_LEVEL`, with `INFO` as the default when the variable is unset. Values are case-insensitive and may include surrounding whitespace.

The configured level sets the JSON handler's minimum threshold: records at that level or higher are written, while lower-level records are filtered out. For example, `INFO` includes informational messages, warnings, and errors but excludes debug messages. An unsupported value causes configuration loading to return an error and prevents application initialization; details are documented in [Configuration](configuration.md#validation).

## Application Logging

`run()` in [`cmd/api/main.go`](../../cmd/api/main.go) uses the configured application logger for the following lifecycle events. Informational events use `Info()`, and failures use `Error()`, subject to the configured minimum level.

- Startup: after database initialization succeeds, the application logs `Database connection established`. Local environment-file loading, configuration-loading, and database-initialization failures are returned to `main()` rather than logged at those call sites.
- Runtime: the application binds the HTTP listener before starting the serving goroutine. The goroutine logs `Starting HTTP server` with an `address` attribute before calling `server.Serve(listener)`. Unexpected serving errors are logged as `HTTP server failed` with an `error` attribute. Listener bind failures are returned to `main()` through the application error path. The application treats `http.ErrServerClosed` as normal shutdown.
- Shutdown: a termination signal produces `Shutdown signal received`. Errors from graceful shutdown and forced closure produce `Graceful shutdown failed` and `Force closing server failed`, respectively, each with an `error` attribute. After shutdown processing and receipt of the server result, the application logs `HTTP server stopped`. Deferred database cleanup logs `Failed to close database connection` with an `error` attribute if closing the pool fails.
- Application failure: when `run()` returns an error, `main()` logs `Application failed` with an `error` attribute and exits with status `1`. This call uses the default `slog` logger; the application does not replace it with `appLogger`, so it does not inherit the application's JSON handler or configured minimum level.

## HTTP Request Logging

The middleware in `internal/http/middleware.go` records completed HTTP requests using the configured application logger.

Each request log contains five request attributes.

| Attribute | Description |
|---|---|
| `request_id` | Server-generated request identifier |
| `method` | HTTP method |
| `path` | Requested URL path, excluding query parameters |
| `status` | HTTP response status code |
| `duration_ms` | Request duration in milliseconds |

The middleware logs responses with status codes of 500 or higher at `ERROR` level and all other completed responses at `INFO` level. When a handler writes a response body without explicitly setting a status code, the middleware records an implicit `200 OK`.

### Request Identification

The request ID middleware uses `crypto/rand` to generate a cryptographically secure 128-bit identifier for each incoming request and encodes it as a 32-character hexadecimal string.

The middleware generates its own ID even when the client supplies an `X-Request-ID` header. It stores the generated ID in the request context and returns it through the `X-Request-ID` response header. The request-logging middleware reads the same ID from the context, allowing the response and its log record to be correlated.

### Middleware Ordering

The request ID middleware wraps the request-logging middleware. This makes the generated ID available in the context when the logging middleware records the completed request.

## Testing

Tests in [`internal/logger/logger_test.go`](../../internal/logger/logger_test.go) pass a `bytes.Buffer` to `New()` to capture output in memory without writing to standard output or a file.

The JSON-output test writes an informational record and decodes it with `json.Unmarshal()`, verifying that the output is valid JSON. It checks the exact `msg` and `level` values and confirms that the `order_id` and `operation` attributes retain their supplied string values. The order-creation message is a test example, not an implemented application event.

The filtering test configures an `INFO` minimum level, then emits debug, informational, warning, and error messages. It checks the captured text to confirm that the debug message is absent and the other three messages are present; it does not decode each record or check their severity fields individually.

These tests cover logger construction and output behavior in isolation. They do not verify timestamps, error-attribute serialization, thresholds other than `INFO`, writer failures, or application lifecycle logging through `run()` and `main()`.

Run the logger tests from the repository root:

```cmd
go test ./internal/logger -count=1 -v
```

## Current Limitations

The request-logging response writer exposes the standard `http.ResponseWriter` methods only. Optional interfaces such as `http.Flusher`, `http.Hijacker`, `http.Pusher`, and `io.ReaderFrom` are unavailable through this middleware. The wrapper omits the `Unwrap` method that `http.ResponseController` uses to reach the underlying writer.

The application writes its configured JSON logs to standard output. The logger accepts any `io.Writer`, but file output, rotation, retention, and log shipping are outside the application configuration. Collecting and retaining standard-output logs requires external tooling.

HTTP request logging records the request ID, method, path, response status, and duration. It excludes query parameters and request and response bodies.

Request IDs support correlation within this application. Propagating a trusted correlation ID across services is outside the current implementation.

The logger omits source locations and stack traces.

The final application-failure message uses the default `slog` logger, which has its own output format separate from the configured JSON logs.
