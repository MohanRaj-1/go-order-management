package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestServeHTTP_StartupFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve listener: %v", err)
	}
	defer listener.Close()

	server := &http.Server{
		Addr: listener.Addr().String(),
	}

	err = serveHTTP(
		context.Background(),
		server,
		testLogger(),
		time.Second,
	)

	if err == nil {
		t.Fatal("expected startup error, got nil")
	}
}

func TestServeHTTP_GracefulShutdown(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	shutdownStarted := make(chan struct{})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve address: %v", err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release address: %v", err)
	}

	server := &http.Server{
		Addr: addr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(requestStarted)
			select {
			case <-releaseRequest:
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("completed"))
			case <-r.Context().Done():
			}
		}),
	}
	server.RegisterOnShutdown(func() { close(shutdownStarted) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer server.Close()

	serveResult := make(chan error, 1)
	go func() {
		serveResult <- serveHTTP(ctx, server, testLogger(), 2*time.Second)
	}()

	// Probe the listener without starting the handler's blocking request.
	startupDeadline := time.After(2 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		select {
		case err := <-serveResult:
			t.Fatalf("server stopped during startup: %v", err)
		case <-startupDeadline:
			t.Fatalf("wait for listener: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}

	type responseResult struct {
		response *http.Response
		err      error
	}
	responseResultCh := make(chan responseResult, 1)
	client := &http.Client{Timeout: 3 * time.Second}
	go func() {
		response, err := client.Get("http://" + addr)
		responseResultCh <- responseResult{response, err}
	}()

	select {
	case <-requestStarted:
	case result := <-responseResultCh:
		if result.response != nil {
			result.response.Body.Close()
		}
		t.Fatalf("request finished before the handler started: %v", result.err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the handler to start")
	}
	cancel()

	select {
	case <-shutdownStarted:
	case err := <-serveResult:
		t.Fatalf("server stopped before shutdown began: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for shutdown to begin")
	}
	select {
	case err := <-serveResult:
		t.Fatalf("server stopped before active request completed: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseRequest)

	result := <-responseResultCh
	if result.err != nil {
		t.Fatalf("request failed: %v", result.err)
	}
	defer result.response.Body.Close()
	body, err := io.ReadAll(result.response.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	if result.response.StatusCode != http.StatusOK || string(body) != "completed" {
		t.Errorf("response = %d %q, want 200 %q", result.response.StatusCode, body, "completed")
	}

	select {
	case err := <-serveResult:
		if err != nil {
			t.Fatalf("serveHTTP returned an error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for serveHTTP to return")
	}
}

func TestServeHTTP_ForcedShutdownAfterTimeout(t *testing.T) {
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve address: %v", err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release address: %v", err)
	}

	server := &http.Server{
		Addr: addr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(requestStarted)

			// Deliberately ignore request cancellation.
			<-releaseRequest

			w.WriteHeader(http.StatusOK)
		}),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Ensure the handler is eventually released, even if the test fails.
	defer close(releaseRequest)

	serveResult := make(chan error, 1)
	go func() {
		serveResult <- serveHTTP(ctx, server, testLogger(), 150*time.Millisecond)
	}()

	// Wait until the listener is accepting connections.
	startupDeadline := time.After(2 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}

		select {
		case serveErr := <-serveResult:
			t.Fatalf("server stopped during startup: %v", serveErr)
		case <-startupDeadline:
			t.Fatalf("wait for listener: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}

	requestResult := make(chan error, 1)
	go func() {
		response, err := http.Get("http://" + addr)
		if err != nil {
			requestResult <- err
			return
		}
		defer response.Body.Close()
		requestResult <- nil
	}()

	select {
	case <-requestStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for handler to start")
	}

	cancel()

	select {
	case err := <-serveResult:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serveHTTP did not return after shutdown timeout")
	}

	select {
	case err := <-requestResult:
		if err == nil {
			t.Error("expected the active request connection to be closed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the client request to finish")
	}
}

func TestServeHTTP_ContextAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	server := &http.Server{
		Addr: "127.0.0.1:0",
	}

	err := serveHTTP(ctx, server, testLogger(), time.Second)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}
