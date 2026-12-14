package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	)

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           mux,
		ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
		ReadTimeout:       cfg.HTTPReadTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
	}

	serverErrors := make(chan error, 1)

	go func() {
		appLogger.Info("Starting HTTP server", "address", server.Addr)
		serverErrors <- server.ListenAndServe()
	}()

	signalCtx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	var serverErr error
	serverResultReceived := false

	select {
	case err := <-serverErrors:
		serverResultReceived = true

		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr = fmt.Errorf("HTTP server failed: %w", err)
			appLogger.Error("HTTP server failed", "error", err)
		}

	case <-signalCtx.Done():
		appLogger.Info("Shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		cfg.HTTPShutdownTimeout,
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
