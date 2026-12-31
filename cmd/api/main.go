package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/MohanRaj-1/go-order-management/internal/config"
	"github.com/MohanRaj-1/go-order-management/internal/customer"
	"github.com/MohanRaj-1/go-order-management/internal/database"
	httpapi "github.com/MohanRaj-1/go-order-management/internal/http"
	"github.com/MohanRaj-1/go-order-management/internal/inventory"
	"github.com/MohanRaj-1/go-order-management/internal/logger"
	"github.com/MohanRaj-1/go-order-management/internal/metrics"
	"github.com/MohanRaj-1/go-order-management/internal/order"
	"github.com/MohanRaj-1/go-order-management/internal/product"
	"github.com/joho/godotenv"
)

func main() {
	if err := run(); err != nil {
		slog.Error("Application failed", "error", err)
		os.Exit(1)
	}
}

func run() (err error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("load local environment file: %w", err)
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}

	appLogger := logger.New(os.Stdout, cfg.LogLevel)

	m, err := metrics.New()
	if err != nil {
		return fmt.Errorf("initialize metrics: %w", err)
	}

	dbCtx, dbCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dbCancel()

	db, err := database.Open(dbCtx, cfg.DatabaseURL, database.DefaultConfig())
	if err != nil {
		return fmt.Errorf("initialize database: %w", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			appLogger.Error("Failed to close database connection", "error", closeErr)
			err = errors.Join(err, fmt.Errorf("close database: %w", closeErr))
		}
	}()

	if err := m.RegisterDBStats(db); err != nil {
		return fmt.Errorf("register database metrics: %w", err)
	}

	appLogger.Info("Database connection established")

	customerRepository := customer.NewPostgresRepository(db)
	customerService := customer.NewService(customerRepository)
	customerHandler := httpapi.NewCustomerHandler(customerService)

	transactionManager := database.NewTransactionManager(db)
	productService := product.NewService(db, transactionManager)
	productHandler := httpapi.NewProductHandler(productService)

	inventoryRepository := inventory.NewPostgresRepository(db)
	inventoryService := inventory.NewService(inventoryRepository)
	inventoryHandler := httpapi.NewInventoryHandler(inventoryService)

	orderService := order.NewService(db, transactionManager)
	orderHandler := httpapi.NewOrderHandler(orderService)
	mux := newRouter(
		customerHandler,
		productHandler,
		inventoryHandler,
		orderHandler,
		db,
		m,
	)

	server := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: httpapi.RequestIDMiddleware(
			httpapi.RequestLoggingMiddleware(
				appLogger,
				httpapi.MetricsMiddleware(m, mux),
			),
		),
		ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
		ReadTimeout:       cfg.HTTPReadTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
	}

	signalCtx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	return serveHTTP(signalCtx, server, appLogger, cfg.HTTPShutdownTimeout)
}

func serveHTTP(
	ctx context.Context,
	server *http.Server,
	appLogger *slog.Logger,
	shutdownTimeout time.Duration,
) error {

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("HTTP server context already cancelled: %w", err)
	}

	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		appLogger.Error("HTTP server failed", "error", err)
		return fmt.Errorf("HTTP server failed: %w", err)
	}

	serverErrors := make(chan error, 1)

	go func() {
		appLogger.Info("Starting HTTP server", "address", server.Addr)
		serverErrors <- server.Serve(listener)
	}()

	var serverErr error
	serverResultReceived := false

	select {
	case err := <-serverErrors:
		serverResultReceived = true

		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr = fmt.Errorf("HTTP server failed: %w", err)
			appLogger.Error("HTTP server failed", "error", err)
		}

	case <-ctx.Done():
		appLogger.Info("Shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		shutdownTimeout,
	)
	defer cancel()

	shutdownErr := server.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		appLogger.Error("Graceful shutdown failed", "error", shutdownErr)

		if closeErr := server.Close(); closeErr != nil {
			appLogger.Error("Force closing server failed", "error", closeErr)
			shutdownErr = errors.Join(shutdownErr, closeErr)
		}
	}

	if closeErr := listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
		shutdownErr = errors.Join(shutdownErr, fmt.Errorf("close HTTP listener: %w", closeErr))
	}

	if !serverResultReceived {
		err := <-serverErrors
		serverResultReceived = true

		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr = fmt.Errorf("HTTP server failed: %w", err)
			appLogger.Error("HTTP server failed", "error", err)
		}
	}

	appLogger.Info("HTTP server stopped")

	if serverErr != nil && shutdownErr != nil {
		return errors.Join(
			serverErr,
			fmt.Errorf("shutdown failed: %w", shutdownErr),
		)
	}

	if serverErr != nil {
		return serverErr
	}

	if shutdownErr != nil {
		return fmt.Errorf("shutdown failed: %w", shutdownErr)
	}

	return nil
}
