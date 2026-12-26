package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MohanRaj-1/go-order-management/internal/customer"
	httpapi "github.com/MohanRaj-1/go-order-management/internal/http"
	"github.com/MohanRaj-1/go-order-management/internal/inventory"
	"github.com/MohanRaj-1/go-order-management/internal/metrics"
	"github.com/MohanRaj-1/go-order-management/internal/product"
)

type stubCustomerService struct {
	createdCustomer *customer.Customer
	createErr       error
	createCalls     int
	gotName         string
	gotEmail        string

	getCustomer *customer.Customer
	getErr      error
	getCalls    int
	gotID       int64
}

type stubProductService struct {
	createdProduct *product.Product
	createErr      error
	createCalls    int

	foundProduct *product.Product
	getErr       error
	getCalls     int
	gotID        int64

	gotSKU         string
	gotName        string
	gotDescription string
	gotPrice       int64
}

func (s *stubProductService) CreateProduct(
	ctx context.Context,
	sku, name, description string,
	price int64,
) (*product.Product, error) {
	s.createCalls++
	s.gotSKU = sku
	s.gotName = name
	s.gotDescription = description
	s.gotPrice = price

	return s.createdProduct, s.createErr
}

func (s *stubProductService) GetProductByID(
	ctx context.Context,
	id int64,
) (*product.Product, error) {
	s.getCalls++
	s.gotID = id

	return s.foundProduct, s.getErr
}

func (s *stubCustomerService) CreateCustomer(
	ctx context.Context,
	name, email string,
) (*customer.Customer, error) {
	s.createCalls++
	s.gotName = name
	s.gotEmail = email

	return s.createdCustomer, s.createErr
}
func (s *stubCustomerService) GetCustomerByID(
	ctx context.Context,
	id int64,
) (*customer.Customer, error) {
	s.getCalls++
	s.gotID = id

	return s.getCustomer, s.getErr
}

type stubInventoryService struct {
	inventory *inventory.Inventory
	getErr    error
	getCalls  int
	gotID     int64

	adjustErr   error
	adjustCalls int
	gotDelta    int32

	reserveErr   error
	reserveCalls int
	gotReserve   int32

	releaseErr   error
	releaseCalls int
	gotRelease   int32
}

var _ httpapi.InventoryService = (*stubInventoryService)(nil)

func (s *stubInventoryService) GetInventory(
	ctx context.Context,
	productID int64,
) (*inventory.Inventory, error) {
	s.getCalls++
	s.gotID = productID
	return s.inventory, s.getErr
}

func (s *stubInventoryService) AdjustPhysicalQuantity(
	ctx context.Context,
	productID int64,
	delta int32,
) error {
	s.adjustCalls++
	s.gotID = productID
	s.gotDelta = delta
	return s.adjustErr
}

func (s *stubInventoryService) ReserveStock(
	ctx context.Context,
	productID int64,
	quantity int32,
) error {
	s.reserveCalls++
	s.gotID = productID
	s.gotReserve = quantity
	return s.reserveErr
}

func (s *stubInventoryService) ReleaseStock(
	ctx context.Context,
	productID int64,
	quantity int32,
) error {
	s.releaseCalls++
	s.gotID = productID
	s.gotRelease = quantity
	return s.releaseErr
}

type stubReadinessPinger struct{}

func (stubReadinessPinger) PingContext(context.Context) error {
	return nil
}

func TestRouterReady(t *testing.T) {
	mux := newTestRouter(
		t,
		httpapi.NewCustomerHandler(nil),
		httpapi.NewProductHandler(nil),
		httpapi.NewInventoryHandler(nil),
		httpapi.NewOrderHandler(nil),
		stubReadinessPinger{},
	)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))

	if rec.Code != http.StatusOK || rec.Body.String() != "READY\n" {
		t.Errorf("GET /ready returned %d with body %q, want 200 with body %q", rec.Code, rec.Body.String(), "READY\n")
	}
}

func TestRouterHealth(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	customerHandler := httpapi.NewCustomerHandler(&stubCustomerService{})
	productHandler := httpapi.NewProductHandler(&stubProductService{})
	mux := newTestRouter(t, customerHandler, productHandler, httpapi.NewInventoryHandler(nil), httpapi.NewOrderHandler(nil), nil)

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	if got, want := rec.Body.String(), "OK\n"; got != want {
		t.Errorf("expected body %q, got %q", want, got)
	}
}

func TestRouterNotFound(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/missing", nil)
	rec := httptest.NewRecorder()

	customerHandler := httpapi.NewCustomerHandler(&stubCustomerService{})
	productHandler := httpapi.NewProductHandler(&stubProductService{})
	mux := newTestRouter(t, customerHandler, productHandler, httpapi.NewInventoryHandler(nil), httpapi.NewOrderHandler(nil), nil)

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected status %d, got %d", http.StatusNotFound, rec.Code)
	}
}

func TestRouterOrderRoute(t *testing.T) {
	customerHandler := httpapi.NewCustomerHandler(&stubCustomerService{})
	productHandler := httpapi.NewProductHandler(&stubProductService{})
	inventoryHandler := httpapi.NewInventoryHandler(nil)
	orderHandler := httpapi.NewOrderHandler(nil)

	mux := newTestRouter(t, customerHandler, productHandler, inventoryHandler, orderHandler, nil)
	req := httptest.NewRequest(http.MethodGet, "/orders/invalid", nil)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestRouterCreateCustomer(t *testing.T) {
	now := time.Now().UTC()

	created := &customer.Customer{
		ID:        42,
		Name:      "John Doe",
		Email:     "john@example.com",
		CreatedAt: now,
		UpdatedAt: now,
	}

	service := &stubCustomerService{
		createdCustomer: created,
	}

	customerHandler := httpapi.NewCustomerHandler(service)
	productHandler := httpapi.NewProductHandler(&stubProductService{})
	mux := newTestRouter(t, customerHandler, productHandler, httpapi.NewInventoryHandler(nil), httpapi.NewOrderHandler(nil), nil)

	body := `{"name":"John Doe","email":"john@example.com"}`
	req := httptest.NewRequest(
		http.MethodPost,
		"/customers",
		strings.NewReader(body),
	)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status %d, got %d; body: %s",
			http.StatusCreated, rec.Code, rec.Body.String())
	}

	var got struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}

	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if got.ID != 42 || got.Name != "John Doe" || got.Email != "john@example.com" {
		t.Errorf("unexpected customer response: %+v", got)
	}

	if service.createCalls != 1 {
		t.Errorf("expected one service call, got %d", service.createCalls)
	}

	if service.gotName != "John Doe" || service.gotEmail != "john@example.com" {
		t.Errorf("unexpected service arguments: name=%q email=%q",
			service.gotName, service.gotEmail)
	}
}

func TestRouterGetCustomerByID(t *testing.T) {
	now := time.Now().UTC()

	expected := &customer.Customer{
		ID:        42,
		Name:      "John Doe",
		Email:     "john@example.com",
		CreatedAt: now,
		UpdatedAt: now,
	}

	service := &stubCustomerService{
		getCustomer: expected,
	}

	customerHandler := httpapi.NewCustomerHandler(service)
	productHandler := httpapi.NewProductHandler(&stubProductService{})
	mux := newTestRouter(t, customerHandler, productHandler, httpapi.NewInventoryHandler(nil), httpapi.NewOrderHandler(nil), nil)

	req := httptest.NewRequest(
		http.MethodGet,
		"/customers/42",
		nil,
	)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d; body: %s",
			http.StatusOK, rec.Code, rec.Body.String())
	}

	var got struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}

	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if got.ID != expected.ID ||
		got.Name != expected.Name ||
		got.Email != expected.Email {
		t.Errorf("unexpected customer response: %+v", got)
	}

	if service.getCalls != 1 {
		t.Errorf("expected one service call, got %d", service.getCalls)
	}

	if service.gotID != 42 {
		t.Errorf("expected service ID 42, got %d", service.gotID)
	}
}

func TestRouterCreateProduct(t *testing.T) {
	now := time.Now().UTC()
	created := &product.Product{
		ID:          101,
		SKU:         "LAPTOP-001",
		Name:        "Laptop",
		Description: "Development laptop",
		Price:       7500000,
		Status:      product.ProductStatus("ACTIVE"),
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	service := &stubProductService{createdProduct: created}
	customerHandler := httpapi.NewCustomerHandler(&stubCustomerService{})
	productHandler := httpapi.NewProductHandler(service)
	mux := newTestRouter(t, customerHandler, productHandler, httpapi.NewInventoryHandler(nil), httpapi.NewOrderHandler(nil), nil)

	body := `{"sku":"LAPTOP-001","name":"Laptop","description":"Development laptop","price":7500000}`
	req := httptest.NewRequest(http.MethodPost, "/products", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status %d, got %d; body: %s",
			http.StatusCreated, rec.Code, rec.Body.String())
	}

	var got struct {
		ID          int64                 `json:"id"`
		SKU         string                `json:"sku"`
		Name        string                `json:"name"`
		Description string                `json:"description"`
		Price       int64                 `json:"price"`
		Status      product.ProductStatus `json:"status"`
		CreatedAt   time.Time             `json:"created_at"`
		UpdatedAt   time.Time             `json:"updated_at"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.ID != created.ID || got.SKU != created.SKU || got.Name != created.Name ||
		got.Description != created.Description || got.Price != created.Price || got.Status != created.Status ||
		!got.CreatedAt.Equal(created.CreatedAt) || !got.UpdatedAt.Equal(created.UpdatedAt) {
		t.Errorf("unexpected product response: %+v, want %+v", got, *created)
	}

	if service.createCalls != 1 {
		t.Errorf("expected one service call, got %d", service.createCalls)
	}
	if service.gotSKU != created.SKU || service.gotName != created.Name ||
		service.gotDescription != created.Description || service.gotPrice != created.Price {
		t.Errorf("unexpected service arguments: sku=%q name=%q description=%q price=%d",
			service.gotSKU, service.gotName, service.gotDescription, service.gotPrice)
	}
}

func TestRouterGetProductByID(t *testing.T) {
	now := time.Now().UTC()
	expected := &product.Product{
		ID:          101,
		SKU:         "LAPTOP-001",
		Name:        "Laptop",
		Description: "Development laptop",
		Price:       7500000,
		Status:      product.ProductStatus("ACTIVE"),
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	service := &stubProductService{
		foundProduct: expected,
	}
	customerHandler := httpapi.NewCustomerHandler(&stubCustomerService{})
	productHandler := httpapi.NewProductHandler(service)
	mux := newTestRouter(t, customerHandler, productHandler, httpapi.NewInventoryHandler(nil), httpapi.NewOrderHandler(nil), nil)

	req := httptest.NewRequest(http.MethodGet, "/products/101", nil)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d; body: %s",
			http.StatusOK, rec.Code, rec.Body.String())
	}

	var got struct {
		ID          int64                 `json:"id"`
		SKU         string                `json:"sku"`
		Name        string                `json:"name"`
		Description string                `json:"description"`
		Price       int64                 `json:"price"`
		Status      product.ProductStatus `json:"status"`
		CreatedAt   time.Time             `json:"created_at"`
		UpdatedAt   time.Time             `json:"updated_at"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.ID != expected.ID || got.SKU != expected.SKU || got.Name != expected.Name ||
		got.Description != expected.Description || got.Price != expected.Price || got.Status != expected.Status ||
		!got.CreatedAt.Equal(expected.CreatedAt) || !got.UpdatedAt.Equal(expected.UpdatedAt) {
		t.Errorf("unexpected product response: %+v, want %+v", got, *expected)
	}

	if service.getCalls != 1 {
		t.Errorf("expected one service call, got %d", service.getCalls)
	}
	if service.gotID != 101 {
		t.Errorf("expected service ID 101, got %d", service.gotID)
	}
}

func TestRouterGetInventory(t *testing.T) {
	now := time.Now().UTC()

	expected := &inventory.Inventory{
		ID:               1,
		ProductID:        101,
		PhysicalQuantity: 20,
		ReservedQuantity: 5,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	service := &stubInventoryService{
		inventory: expected,
	}

	customerHandler := httpapi.NewCustomerHandler(&stubCustomerService{})
	productHandler := httpapi.NewProductHandler(&stubProductService{})
	inventoryHandler := httpapi.NewInventoryHandler(service)

	mux := newTestRouter(t, customerHandler, productHandler, inventoryHandler, httpapi.NewOrderHandler(nil), nil)

	req := httptest.NewRequest(
		http.MethodGet,
		"/products/101/inventory",
		nil,
	)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf(
			"expected status %d, got %d; body: %s",
			http.StatusOK,
			rec.Code,
			rec.Body.String(),
		)
	}

	var got struct {
		ID                int64     `json:"id"`
		ProductID         int64     `json:"product_id"`
		PhysicalQuantity  int32     `json:"physical_quantity"`
		ReservedQuantity  int32     `json:"reserved_quantity"`
		AvailableQuantity int32     `json:"available_quantity"`
		CreatedAt         time.Time `json:"created_at"`
		UpdatedAt         time.Time `json:"updated_at"`
	}

	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if got.ID != expected.ID ||
		got.ProductID != expected.ProductID ||
		got.PhysicalQuantity != expected.PhysicalQuantity ||
		got.ReservedQuantity != expected.ReservedQuantity ||
		got.AvailableQuantity != expected.AvailableQuantity() ||
		!got.CreatedAt.Equal(expected.CreatedAt) ||
		!got.UpdatedAt.Equal(expected.UpdatedAt) {
		t.Errorf("unexpected inventory response: %+v", got)
	}

	if service.getCalls != 1 {
		t.Errorf("expected one service call, got %d", service.getCalls)
	}

	if service.gotID != 101 {
		t.Errorf("expected service product ID 101, got %d", service.gotID)
	}
}

func TestRouterAdjustPhysicalQuantity(t *testing.T) {
	service := &stubInventoryService{}

	customerHandler := httpapi.NewCustomerHandler(&stubCustomerService{})
	productHandler := httpapi.NewProductHandler(&stubProductService{})
	inventoryHandler := httpapi.NewInventoryHandler(service)

	mux := newTestRouter(t, customerHandler, productHandler, inventoryHandler, httpapi.NewOrderHandler(nil), nil)

	body := `{"delta":20}`
	req := httptest.NewRequest(
		http.MethodPatch,
		"/products/101/inventory/physical-quantity",
		strings.NewReader(body),
	)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf(
			"expected status %d, got %d; body: %s",
			http.StatusNoContent,
			rec.Code,
			rec.Body.String(),
		)
	}

	if rec.Body.Len() != 0 {
		t.Errorf("expected empty response body, got %q", rec.Body.String())
	}

	if service.adjustCalls != 1 {
		t.Errorf("expected one service call, got %d", service.adjustCalls)
	}

	if service.gotID != 101 {
		t.Errorf("expected product ID 101, got %d", service.gotID)
	}

	if service.gotDelta != 20 {
		t.Errorf("expected delta 20, got %d", service.gotDelta)
	}
}

func TestRouterReserveStock(t *testing.T) {
	service := &stubInventoryService{}

	customerHandler := httpapi.NewCustomerHandler(&stubCustomerService{})
	productHandler := httpapi.NewProductHandler(&stubProductService{})
	inventoryHandler := httpapi.NewInventoryHandler(service)

	mux := newTestRouter(t, customerHandler, productHandler, inventoryHandler, httpapi.NewOrderHandler(nil), nil)

	body := `{"quantity":5}`
	req := httptest.NewRequest(
		http.MethodPost,
		"/products/101/inventory/reservations",
		strings.NewReader(body),
	)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf(
			"expected status %d, got %d; body: %s",
			http.StatusNoContent,
			rec.Code,
			rec.Body.String(),
		)
	}

	if rec.Body.Len() != 0 {
		t.Errorf("expected empty response body, got %q", rec.Body.String())
	}

	if service.reserveCalls != 1 {
		t.Errorf("expected one service call, got %d", service.reserveCalls)
	}

	if service.gotID != 101 {
		t.Errorf("expected product ID 101, got %d", service.gotID)
	}

	if service.gotReserve != 5 {
		t.Errorf("expected quantity 5, got %d", service.gotReserve)
	}
}

func TestRouterReleaseStock(t *testing.T) {
	service := &stubInventoryService{}

	customerHandler := httpapi.NewCustomerHandler(&stubCustomerService{})
	productHandler := httpapi.NewProductHandler(&stubProductService{})
	inventoryHandler := httpapi.NewInventoryHandler(service)

	mux := newTestRouter(t, customerHandler, productHandler, inventoryHandler, httpapi.NewOrderHandler(nil), nil)

	body := `{"quantity":5}`
	req := httptest.NewRequest(
		http.MethodPost,
		"/products/101/inventory/reservations/release",
		strings.NewReader(body),
	)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf(
			"expected status %d, got %d; body: %s",
			http.StatusNoContent,
			rec.Code,
			rec.Body.String(),
		)
	}

	if rec.Body.Len() != 0 {
		t.Errorf("expected empty response body, got %q", rec.Body.String())
	}

	if service.releaseCalls != 1 {
		t.Errorf("expected one service call, got %d", service.releaseCalls)
	}

	if service.gotID != 101 {
		t.Errorf("expected product ID 101, got %d", service.gotID)
	}

	if service.gotRelease != 5 {
		t.Errorf("expected quantity 5, got %d", service.gotRelease)
	}
}

func newTestRouter(
	t *testing.T,
	customerHandler *httpapi.CustomerHandler,
	productHandler *httpapi.ProductHandler,
	inventoryHandler *httpapi.InventoryHandler,
	orderHandler *httpapi.OrderHandler,
	db httpapi.DBPinger,
) *http.ServeMux {
	t.Helper()

	m, err := metrics.New()
	if err != nil {
		t.Fatalf("create metrics: %v", err)
	}

	return newRouter(
		customerHandler,
		productHandler,
		inventoryHandler,
		orderHandler,
		db,
		m,
	)
}

func TestRouterMetrics(t *testing.T) {
	m, err := metrics.New()
	if err != nil {
		t.Fatalf("create metrics: %v", err)
	}

	mux := newRouter(
		httpapi.NewCustomerHandler(nil),
		httpapi.NewProductHandler(nil),
		httpapi.NewInventoryHandler(nil),
		httpapi.NewOrderHandler(nil),
		nil,
		m,
	)

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	if !strings.Contains(rec.Body.String(), "http_requests_in_flight") {
		t.Error("expected metrics response to contain http_requests_in_flight")
	}
}
