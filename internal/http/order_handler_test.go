package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MohanRaj-1/go-order-management/internal/customer"
	"github.com/MohanRaj-1/go-order-management/internal/inventory"
	"github.com/MohanRaj-1/go-order-management/internal/order"
	"github.com/MohanRaj-1/go-order-management/internal/product"
)

type fakeOrderService struct {
	createResult *order.CreateOrderResult
	createErr    error

	createCalls       int
	gotContext        context.Context
	gotCustomerID     int64
	gotItems          []order.OrderItemInput
	gotIdempotencyKey string

	createdOrder    *order.Order
	getOrderCalls   int
	getOrderContext context.Context
	getOrderID      int64
	getOrderErr     error

	updateOrderCalls   int
	updateOrderContext context.Context
	updateOrderID      int64
	updateOrderStatus  order.OrderStatus
	updateOrderErr     error

	listCustomerOrdersCalls   int
	listCustomerOrdersContext context.Context
	listCustomerOrdersID      int64
	listCustomerOrdersLimit   int
	listCustomerOrdersOffset  int
	listCustomerOrdersResult  []order.OrderSummary
	listCustomerOrdersTotal   int64
	listCustomerOrdersErr     error
}

var _ OrderService = (*fakeOrderService)(nil)

func (f *fakeOrderService) CreateOrder(
	ctx context.Context,
	customerID int64,
	items []order.OrderItemInput,
	idempotencyKey string,
) (*order.CreateOrderResult, error) {
	f.createCalls++
	f.gotContext = ctx
	f.gotCustomerID = customerID
	f.gotItems = slices.Clone(items)
	f.gotIdempotencyKey = idempotencyKey

	return f.createResult, f.createErr
}

func (f *fakeOrderService) GetOrder(ctx context.Context, orderID int64) (*order.Order, error) {
	f.getOrderCalls++
	f.getOrderContext = ctx
	f.getOrderID = orderID

	return f.createdOrder, f.getOrderErr
}

func (f *fakeOrderService) ListCustomerOrders(
	ctx context.Context,
	customerID int64,
	limit int,
	offset int,
) ([]order.OrderSummary, int64, error) {
	f.listCustomerOrdersCalls++
	f.listCustomerOrdersContext = ctx
	f.listCustomerOrdersID = customerID
	f.listCustomerOrdersLimit = limit
	f.listCustomerOrdersOffset = offset

	return f.listCustomerOrdersResult, f.listCustomerOrdersTotal, f.listCustomerOrdersErr
}

func (f *fakeOrderService) UpdateOrderStatus(ctx context.Context, orderID int64, nextStatus order.OrderStatus) error {
	f.updateOrderCalls++
	f.updateOrderContext = ctx
	f.updateOrderID = orderID
	f.updateOrderStatus = nextStatus

	return f.updateOrderErr
}

func TestOrderHandler_ListCustomerOrders(t *testing.T) {
	createdAt := time.Date(2026, time.December, 10, 10, 0, 0, 0, time.UTC)
	updatedAt := createdAt.Add(time.Hour)
	summaries := []order.OrderSummary{
		{ID: 502, CustomerID: 42, Status: order.OrderStatusConfirmed, TotalAmount: 5000, ItemCount: 2, CreatedAt: createdAt, UpdatedAt: updatedAt},
		{ID: 501, CustomerID: 42, Status: order.OrderStatusPending, TotalAmount: 2500, ItemCount: 1, CreatedAt: createdAt, UpdatedAt: createdAt},
	}
	wantSummaries := []orderSummaryResponse{
		{ID: 502, CustomerID: 42, Status: order.OrderStatusConfirmed, TotalAmount: 5000, ItemCount: 2, CreatedAt: createdAt, UpdatedAt: updatedAt},
		{ID: 501, CustomerID: 42, Status: order.OrderStatusPending, TotalAmount: 2500, ItemCount: 1, CreatedAt: createdAt, UpdatedAt: createdAt},
	}

	tests := []struct {
		name            string
		path            string
		wantStatus      int
		wantMessage     string
		wantServiceCall bool
		wantLimit       int
		wantOffset      int
		serviceErr      error
		emptyResult     bool
	}{
		{name: "default pagination", path: "/customers/42/orders", wantStatus: http.StatusOK, wantServiceCall: true, wantLimit: 20},
		{name: "explicit pagination", path: "/customers/42/orders?limit=2&offset=4", wantStatus: http.StatusOK, wantServiceCall: true, wantLimit: 2, wantOffset: 4},
		{name: "empty result", path: "/customers/42/orders", wantStatus: http.StatusOK, wantServiceCall: true, wantLimit: 20, emptyResult: true},
		{name: "invalid customer ID", path: "/customers/abc/orders", wantStatus: http.StatusBadRequest, wantMessage: "invalid customer ID"},
		{name: "customer ID overflow", path: "/customers/9223372036854775808/orders", wantStatus: http.StatusBadRequest, wantMessage: "invalid customer ID"},
		{name: "non-integer limit", path: "/customers/42/orders?limit=abc", wantStatus: http.StatusBadRequest, wantMessage: "invalid limit"},
		{name: "non-integer offset", path: "/customers/42/orders?offset=abc", wantStatus: http.StatusBadRequest, wantMessage: "invalid offset"},
		{name: "limit overflow", path: "/customers/42/orders?limit=999999999999999999999999999999", wantStatus: http.StatusBadRequest, wantMessage: "invalid limit"},
		{name: "offset overflow", path: "/customers/42/orders?offset=999999999999999999999999999999", wantStatus: http.StatusBadRequest, wantMessage: "invalid offset"},
		{name: "empty limit", path: "/customers/42/orders?limit=", wantStatus: http.StatusBadRequest, wantMessage: "invalid limit"},
		{name: "empty offset", path: "/customers/42/orders?offset=", wantStatus: http.StatusBadRequest, wantMessage: "invalid offset"},
		{name: "zero limit", path: "/customers/42/orders?limit=0", wantStatus: http.StatusBadRequest, wantMessage: "invalid pagination parameters", wantServiceCall: true, wantLimit: 0, serviceErr: order.ErrInvalidPagination},
		{name: "negative limit", path: "/customers/42/orders?limit=-1", wantStatus: http.StatusBadRequest, wantMessage: "invalid pagination parameters", wantServiceCall: true, wantLimit: -1, serviceErr: order.ErrInvalidPagination},
		{name: "limit above 100", path: "/customers/42/orders?limit=101", wantStatus: http.StatusBadRequest, wantMessage: "invalid pagination parameters", wantServiceCall: true, wantLimit: 101, serviceErr: order.ErrInvalidPagination},
		{name: "negative offset", path: "/customers/42/orders?offset=-1", wantStatus: http.StatusBadRequest, wantMessage: "invalid pagination parameters", wantServiceCall: true, wantLimit: 20, wantOffset: -1, serviceErr: order.ErrInvalidPagination},
		{name: "customer not found", path: "/customers/42/orders", wantStatus: http.StatusNotFound, wantMessage: "customer not found", wantServiceCall: true, wantLimit: 20, serviceErr: fmt.Errorf("get customer: %w", customer.ErrNotFound)},
		{name: "unexpected service error", path: "/customers/42/orders", wantStatus: http.StatusInternalServerError, wantMessage: "Internal Server Error", wantServiceCall: true, wantLimit: 20, serviceErr: errors.New("database connection failed")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &fakeOrderService{listCustomerOrdersErr: tt.serviceErr}
			if tt.wantStatus == http.StatusOK && !tt.emptyResult {
				service.listCustomerOrdersResult = summaries
				service.listCustomerOrdersTotal = 9
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /customers/{customerID}/orders", NewOrderHandler(service).ListCustomerOrders)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := httptest.NewRequest(http.MethodGet, tt.path, nil).WithContext(ctx)
			rec := httptest.NewRecorder()

			mux.ServeHTTP(rec, req)

			if !tt.wantServiceCall {
				if service.listCustomerOrdersCalls != 0 {
					t.Errorf("ListCustomerOrders calls = %d, want 0", service.listCustomerOrdersCalls)
				}
			} else {
				if service.listCustomerOrdersCalls != 1 {
					t.Errorf("ListCustomerOrders calls = %d, want 1", service.listCustomerOrdersCalls)
				}
				if service.listCustomerOrdersID != 42 || service.listCustomerOrdersLimit != tt.wantLimit ||
					service.listCustomerOrdersOffset != tt.wantOffset {
					t.Errorf("ListCustomerOrders arguments = (%d, %d, %d), want (42, %d, %d)",
						service.listCustomerOrdersID, service.listCustomerOrdersLimit, service.listCustomerOrdersOffset,
						tt.wantLimit, tt.wantOffset)
				}
				if service.listCustomerOrdersContext != ctx {
					t.Error("ListCustomerOrders did not receive the request context")
				}
			}
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if tt.wantStatus != http.StatusOK {
				var got errorResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("decode error response: %v", err)
				}
				if got.Error != tt.wantMessage {
					t.Errorf("error = %q, want %q", got.Error, tt.wantMessage)
				}
				return
			}

			var got listCustomerOrdersResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode listing response: %v", err)
			}
			want := listCustomerOrdersResponse{
				Orders: wantSummaries,
				Total:  9,
				Limit:  tt.wantLimit,
				Offset: tt.wantOffset,
			}
			if tt.emptyResult {
				want.Orders = []orderSummaryResponse{}
				want.Total = 0
			}
			// DeepEqual distinguishes an empty JSON array from null or a missing field.
			if !reflect.DeepEqual(got, want) {
				t.Errorf("response = %s, want %+v", rec.Body.String(), want)
			}
		})
	}
}

func TestOrderHandler_UpdateOrderStatus(t *testing.T) {
	const confirmedBody = `{"status":"CONFIRMED"}`
	tests := []struct {
		name           string
		pathID         string
		body           string
		serviceErr     error
		wantHTTPStatus int
		wantMessage    string
		wantOrderID    int64
		wantNextStatus order.OrderStatus
	}{
		{"valid status update", "501", confirmedBody, nil, http.StatusNoContent, "", 501, order.OrderStatusConfirmed},
		{"invalid numeric ID", "abc", confirmedBody, nil, http.StatusBadRequest, "invalid order ID", 0, ""},
		{"ID exceeds int64 range", "9223372036854775808", confirmedBody, nil, http.StatusBadRequest, "invalid order ID", 0, ""},
		{"zero ID", "0", confirmedBody, nil, http.StatusBadRequest, "invalid order ID", 0, ""},
		{"negative ID", "-1", confirmedBody, nil, http.StatusBadRequest, "invalid order ID", 0, ""},
		{"malformed JSON", "501", `{"status":}`, nil, http.StatusBadRequest, "invalid JSON request body", 0, ""},
		{"empty body", "501", "", nil, http.StatusBadRequest, "invalid JSON request body", 0, ""},
		{"missing status", "501", `{}`, order.ErrInvalidStatus, http.StatusBadRequest, "invalid order status", 501, ""},
		{"null status", "501", `{"status":null}`, order.ErrInvalidStatus, http.StatusBadRequest, "invalid order status", 501, ""},
		{"empty status", "501", `{"status":""}`, order.ErrInvalidStatus, http.StatusBadRequest, "invalid order status", 501, ""},
		{"unknown field", "501", `{"status":"CONFIRMED","unexpected":true}`, nil, http.StatusBadRequest, "invalid JSON request body", 0, ""},
		{"multiple JSON values", "501", confirmedBody + ` {"status":"CANCELLED"}`, nil, http.StatusBadRequest, "request body must contain a single JSON value", 0, ""},
		{"oversized body", "501", strings.Repeat(" ", maxRequestBodySize) + confirmedBody, nil, http.StatusRequestEntityTooLarge, "request body too large", 0, ""},
		{"invalid status", "501", `{"status":"UNKNOWN"}`, order.ErrInvalidStatus, http.StatusBadRequest, "invalid order status", 501, "UNKNOWN"},
		{"invalid transition", "501", `{"status":"FULFILLED"}`, order.ErrInvalidStatusTransition, http.StatusConflict, "invalid order status transition", 501, order.OrderStatusFulfilled},
		{"order not found", "999999", confirmedBody, order.ErrNotFound, http.StatusNotFound, "order not found", 999999, order.OrderStatusConfirmed},
		{"unexpected service error", "501", confirmedBody, errors.New("database connection failed"), http.StatusInternalServerError, "Internal Server Error", 501, order.OrderStatusConfirmed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &fakeOrderService{updateOrderErr: tt.serviceErr}
			handler := NewOrderHandler(service)
			mux := http.NewServeMux()
			mux.HandleFunc("PATCH /orders/{id}/status", handler.UpdateOrderStatus)
			req := httptest.NewRequest(http.MethodPatch, "/orders/"+tt.pathID+"/status", strings.NewReader(tt.body))
			ctx, cancel := context.WithCancel(req.Context())
			defer cancel()
			req = req.WithContext(ctx)
			rec := httptest.NewRecorder()

			mux.ServeHTTP(rec, req)

			wantCalls := 0
			if tt.wantOrderID > 0 {
				wantCalls = 1
			}
			if service.updateOrderCalls != wantCalls {
				t.Errorf("UpdateOrderStatus calls = %d, want %d", service.updateOrderCalls, wantCalls)
			}
			if wantCalls == 1 {
				if service.updateOrderID != tt.wantOrderID || service.updateOrderStatus != tt.wantNextStatus {
					t.Errorf("UpdateOrderStatus arguments = (%d, %q), want (%d, %q)",
						service.updateOrderID, service.updateOrderStatus, tt.wantOrderID, tt.wantNextStatus)
				}
				if service.updateOrderContext != ctx {
					t.Error("UpdateOrderStatus did not receive the request context")
				}
			}
			if rec.Code != tt.wantHTTPStatus {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.wantHTTPStatus, rec.Body.String())
			}
			if tt.wantHTTPStatus == http.StatusNoContent {
				if rec.Body.Len() != 0 {
					t.Errorf("body = %q, want empty", rec.Body.String())
				}
				return
			}

			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			var got errorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode error response: %v", err)
			}
			if got.Error != tt.wantMessage {
				t.Errorf("error = %q, want %q", got.Error, tt.wantMessage)
			}
		})
	}
}

func TestOrderHandler_GetOrder(t *testing.T) {
	tests := []struct {
		name        string
		pathID      string
		serviceErr  error
		wantStatus  int
		wantMessage string
		wantID      int64
	}{
		{"existing order", "501", nil, http.StatusOK, "", 501},
		{"invalid numeric format", "abc", nil, http.StatusBadRequest, "invalid order ID", 0},
		{"ID exceeds int64 range", "9223372036854775808", nil, http.StatusBadRequest, "invalid order ID", 0},
		{"zero ID", "0", nil, http.StatusBadRequest, "invalid order ID", 0},
		{"negative ID", "-1", nil, http.StatusBadRequest, "invalid order ID", 0},
		{"order not found", "999999", fmt.Errorf("query order: %w", order.ErrNotFound), http.StatusNotFound, "order not found", 999999},
		{"unexpected service error", "501", errors.New("database connection failed"), http.StatusInternalServerError, "Internal Server Error", 501},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &fakeOrderService{
				createdOrder: &order.Order{
					ID:          501,
					CustomerID:  42,
					Status:      order.OrderStatusPending,
					TotalAmount: 16000000,
					Items: []order.OrderItem{
						{ID: 1, ProductID: 101, Quantity: 2, UnitPrice: 7500000},
						{ID: 2, ProductID: 102, Quantity: 1, UnitPrice: 1000000},
					},
				},
				getOrderErr: tt.serviceErr,
			}
			handler := NewOrderHandler(service)
			mux := http.NewServeMux()
			mux.HandleFunc("GET /orders/{id}", handler.GetOrder)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req := httptest.NewRequest(http.MethodGet, "/orders/"+tt.pathID, nil).WithContext(ctx)
			rec := httptest.NewRecorder()

			mux.ServeHTTP(rec, req)

			if tt.wantID > 0 && service.getOrderContext != req.Context() {
				t.Error("GetOrder did not receive the request context")
			}

			wantCalls := 0
			if tt.wantID > 0 {
				wantCalls = 1
			}
			if service.getOrderCalls != wantCalls {
				t.Errorf("GetOrder calls = %d, want %d", service.getOrderCalls, wantCalls)
			}
			if service.getOrderID != tt.wantID {
				t.Errorf("GetOrder ID = %d, want %d", service.getOrderID, tt.wantID)
			}
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tt.wantStatus, rec.Body.String())
			}

			if tt.wantStatus == http.StatusOK {
				var got orderResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatalf("decode order response: %v", err)
				}
				if got.ID != 501 || got.CustomerID != 42 || got.Status != order.OrderStatusPending {
					t.Errorf("response = %+v, want order 501 for customer 42 with status PENDING", got)
				}
				if got.TotalAmount != 16000000 {
					t.Errorf("total amount = %d, want 16000000", got.TotalAmount)
				}
				wantItems := []orderItemResponse{
					{ID: 1, ProductID: 101, Quantity: 2, UnitPrice: 7500000},
					{ID: 2, ProductID: 102, Quantity: 1, UnitPrice: 1000000},
				}
				if !slices.Equal(got.Items, wantItems) {
					t.Errorf("items = %+v, want %+v", got.Items, wantItems)
				}
				return
			}

			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			var got errorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode error response: %v", err)
			}
			if got.Error != tt.wantMessage {
				t.Errorf("error = %q, want %q", got.Error, tt.wantMessage)
			}
		})
	}
}

func TestOrderHandler_CreateOrder_Success(t *testing.T) {
	idempotencyKey := "create-order-success-001"
	createdAt := time.Date(2026, time.December, 10, 10, 0, 0, 0, time.UTC)
	service := &fakeOrderService{
		createResult: &order.CreateOrderResult{
			Order: &order.Order{
				ID:          501,
				CustomerID:  42,
				Status:      order.OrderStatusPending,
				TotalAmount: 16000000,
				Items: []order.OrderItem{
					{ID: 1, OrderID: 501, ProductID: 101, Quantity: 2, UnitPrice: 7500000},
					{ID: 2, OrderID: 501, ProductID: 102, Quantity: 1, UnitPrice: 1000000},
				},
				CreatedAt: createdAt,
				UpdatedAt: createdAt,
			},
			Replayed: false,
		},
	}
	handler := NewOrderHandler(service)
	req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{
		"customer_id": 42,
		"items": [
			{"product_id": 101, "quantity": 2},
			{"product_id": 102, "quantity": 1}
		]
	}`))
	req.Header.Set("Idempotency-Key", idempotencyKey)
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()

	handler.CreateOrder(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}

	if service.createCalls != 1 {
		t.Errorf("CreateOrder calls = %d, want 1", service.createCalls)
	}
	if service.gotContext != req.Context() {
		t.Error("CreateOrder did not receive the request context")
	}
	if service.gotCustomerID != 42 {
		t.Errorf("customer ID = %d, want 42", service.gotCustomerID)
	}
	if service.gotIdempotencyKey != idempotencyKey {
		t.Errorf(
			"idempotency key = %q, want %q",
			service.gotIdempotencyKey,
			idempotencyKey,
		)
	}
	wantItems := []order.OrderItemInput{
		{ProductID: 101, Quantity: 2},
		{ProductID: 102, Quantity: 1},
	}
	if !slices.Equal(service.gotItems, wantItems) {
		t.Errorf("service items = %+v, want %+v", service.gotItems, wantItems)
	}

	var got orderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	want := orderResponse{
		ID:          501,
		CustomerID:  42,
		Status:      order.OrderStatusPending,
		TotalAmount: 16000000,
		Items: []orderItemResponse{
			{ID: 1, ProductID: 101, Quantity: 2, UnitPrice: 7500000},
			{ID: 2, ProductID: 102, Quantity: 1, UnitPrice: 1000000},
		},
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
}

func TestOrderHandler_CreateOrder_Replay(t *testing.T) {
	idempotencyKey := "create-order-replay-001"
	createdAt := time.Date(2026, time.December, 10, 10, 0, 0, 0, time.UTC)

	service := &fakeOrderService{
		createResult: &order.CreateOrderResult{
			Order: &order.Order{
				ID:          501,
				CustomerID:  42,
				Status:      order.OrderStatusConfirmed,
				TotalAmount: 16000000,
				Items: []order.OrderItem{
					{ID: 1, OrderID: 501, ProductID: 101, Quantity: 2, UnitPrice: 7500000},
				},
				CreatedAt: createdAt,
				UpdatedAt: createdAt,
			},
			Replayed: true,
		},
	}

	handler := NewOrderHandler(service)
	req := httptest.NewRequest(
		http.MethodPost,
		"/orders",
		strings.NewReader(`{
            "customer_id": 42,
            "items": [{"product_id": 101, "quantity": 2}]
        }`),
	)
	req.Header.Set("Idempotency-Key", idempotencyKey)

	rec := httptest.NewRecorder()
	handler.CreateOrder(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}

	if service.createCalls != 1 {
		t.Errorf("CreateOrder calls = %d, want 1", service.createCalls)
	}

	if service.gotIdempotencyKey != idempotencyKey {
		t.Errorf("idempotency key = %q, want %q", service.gotIdempotencyKey, idempotencyKey)
	}

	var got orderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if got.ID != 501 {
		t.Errorf("order ID = %d, want 501", got.ID)
	}
	if got.Status != order.OrderStatusConfirmed {
		t.Errorf("order status = %q, want %q", got.Status, order.OrderStatusConfirmed)
	}
}

func TestOrderHandler_CreateOrder_InvalidIdempotencyKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
	}{
		{
			name: "missing key",
			key:  "",
		},
		{
			name: "whitespace-only key",
			key:  "   \t ",
		},
		{
			name: "key exceeds 255 bytes",
			key:  strings.Repeat("a", 256),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &fakeOrderService{}
			handler := NewOrderHandler(service)

			req := httptest.NewRequest(
				http.MethodPost,
				"/orders",
				strings.NewReader(`{"customer_id":42,"items":[{"product_id":101,"quantity":1}]}`),
			)

			if tt.key != "" {
				req.Header.Set("Idempotency-Key", tt.key)
			}

			rec := httptest.NewRecorder()
			handler.CreateOrder(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf(
					"status = %d, want %d; body: %s",
					rec.Code,
					http.StatusBadRequest,
					rec.Body.String(),
				)
			}

			if service.createCalls != 0 {
				t.Errorf("CreateOrder calls = %d, want 0", service.createCalls)
			}
		})
	}
}

func TestOrderHandler_CreateOrder_PreservesIdempotencyKey(t *testing.T) {
	idempotencyKey := "  create-order-001  "

	service := &fakeOrderService{
		createResult: &order.CreateOrderResult{
			Order: &order.Order{
				ID:         501,
				CustomerID: 42,
				Status:     order.OrderStatusPending,
			},
			Replayed: false,
		},
	}

	handler := NewOrderHandler(service)
	req := httptest.NewRequest(
		http.MethodPost,
		"/orders",
		strings.NewReader(`{
            "customer_id": 42,
            "items": [{"product_id": 101, "quantity": 1}]
        }`),
	)
	req.Header.Set("Idempotency-Key", idempotencyKey)

	rec := httptest.NewRecorder()
	handler.CreateOrder(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}

	if service.gotIdempotencyKey != idempotencyKey {
		t.Errorf(
			"idempotency key = %q, want exact value %q",
			service.gotIdempotencyKey,
			idempotencyKey,
		)
	}
}

func TestOrderHandler_CreateOrder_ServiceErrors(t *testing.T) {
	tests := []struct {
		name        string
		serviceErr  error
		wantStatus  int
		wantMessage string
	}{
		{"invalid idempotency key", order.ErrInvalidIdempotencyKey, http.StatusBadRequest, "invalid idempotency key"},
		{"idempotency key conflict", order.ErrIdempotencyKeyConflict, http.StatusConflict, "idempotency key already used with a different request"},
		{"invalid customer ID", order.ErrInvalidCustomerID, http.StatusBadRequest, "invalid customer ID"},
		{"empty order", order.ErrEmptyOrder, http.StatusBadRequest, "order must contain at least one item"},
		{"invalid product ID", order.ErrInvalidProductID, http.StatusBadRequest, "invalid product ID"},
		{"invalid quantity", order.ErrInvalidQuantity, http.StatusBadRequest, "invalid item quantity"},
		{"quantity overflow", order.ErrQuantityOverflow, http.StatusBadRequest, "combined item quantity is too large"},
		{"total overflow", order.ErrTotalAmountOverflow, http.StatusBadRequest, "order total is too large"},
		{"customer not found", customer.ErrNotFound, http.StatusNotFound, "customer not found"},
		{"product not found", product.ErrNotFound, http.StatusNotFound, "product not found"},
		{"inactive product", order.ErrInactiveProduct, http.StatusConflict, "product is inactive"},
		{"insufficient stock", inventory.ErrInsufficientStock, http.StatusConflict, "insufficient available stock"},
		{"unexpected error", errors.New("database connection failed"), http.StatusInternalServerError, "Internal Server Error"},
	}

	const body = `{"customer_id":42,"items":[{"product_id":101,"quantity":2}]}`
	const internalDetail = "internal order service diagnostic"

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &fakeOrderService{
				createErr: fmt.Errorf("%s: %w", internalDetail, tt.serviceErr),
			}
			handler := NewOrderHandler(service)
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body))
			req.Header.Set("Idempotency-Key", "service-error-test-001")
			rec := httptest.NewRecorder()

			handler.CreateOrder(rec, req)

			if service.createCalls != 1 {
				t.Errorf("CreateOrder calls = %d, want 1", service.createCalls)
			}
			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d; body: %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}

			var got map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode error response: %v", err)
			}
			// Check the entire payload so extra fields cannot expose internal details.
			want := map[string]string{"error": tt.wantMessage}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("response = %v, want %v", got, want)
			}
		})
	}
}

func TestOrderHandler_CreateOrder_InvalidRequestBody(t *testing.T) {
	const validBody = `{"customer_id":42,"items":[{"product_id":101,"quantity":2}]}`
	padding := strings.Repeat(" ", maxRequestBodySize)

	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{"malformed JSON", `{"customer_id":}`, http.StatusBadRequest},
		{"empty body", "", http.StatusBadRequest},
		{"JSON null", "null", http.StatusBadRequest},
		{"unknown field", `{"customer_id":42,"items":[{"product_id":101,"quantity":2}],"unexpected":true}`, http.StatusBadRequest},
		{"multiple JSON values", validBody + "\n" + validBody, http.StatusBadRequest},
		{"invalid trailing content", validBody + " invalid", http.StatusBadRequest},
		{"oversized before first JSON value", padding + validBody, http.StatusRequestEntityTooLarge},
		{"oversized after first JSON value", validBody + padding, http.StatusRequestEntityTooLarge},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &fakeOrderService{}
			handler := NewOrderHandler(service)
			req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(tt.body))
			req.Header.Set("Idempotency-Key", "invalid-body-test-001")
			rec := httptest.NewRecorder()

			handler.CreateOrder(rec, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d; body: %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if service.createCalls != 0 {
				t.Errorf("CreateOrder calls = %d, want 0", service.createCalls)
			}
		})
	}
}

func TestOrderHandler_CreateOrder_EmptyResponseItems(t *testing.T) {
	service := &fakeOrderService{
		createResult: &order.CreateOrderResult{
			Order: &order.Order{
				ID:         501,
				CustomerID: 42,
				Status:     order.OrderStatusPending,
			},
			Replayed: false,
		},
	}
	handler := NewOrderHandler(service)
	const body = `{"customer_id":42,"items":[{"product_id":101,"quantity":2}]}`
	req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body))
	req.Header.Set("Idempotency-Key", "empty-response-items-001")
	rec := httptest.NewRecorder()

	handler.CreateOrder(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusCreated, rec.Body.String())
	}

	var got struct {
		Items json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if string(got.Items) != "[]" {
		t.Errorf("items JSON = %q, want []", got.Items)
	}
}

func TestOrderHandler_CreateOrder_NilResult(t *testing.T) {
	service := &fakeOrderService{
		createResult: nil,
		createErr:    nil,
	}
	handler := NewOrderHandler(service)

	const body = `{"customer_id":42,"items":[{"product_id":101,"quantity":2}]}`
	req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body))
	req.Header.Set("Idempotency-Key", "nil-result-test-001")
	rec := httptest.NewRecorder()

	handler.CreateOrder(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d; body: %s",
			rec.Code, http.StatusInternalServerError, rec.Body.String())
	}

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}

	var got errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode error response: %v", err)
	}

	if got.Error != http.StatusText(http.StatusInternalServerError) {
		t.Errorf("error = %q, want %q",
			got.Error, http.StatusText(http.StatusInternalServerError))
	}

	if service.createCalls != 1 {
		t.Errorf("CreateOrder calls = %d, want 1", service.createCalls)
	}
}

func TestOrderHandler_GetOrder_NilResult(t *testing.T) {
	service := &fakeOrderService{
		createdOrder: nil,
		getOrderErr:  nil,
	}
	handler := NewOrderHandler(service)

	req := httptest.NewRequest(http.MethodGet, "/orders/501", nil)
	req.SetPathValue("id", "501")
	rec := httptest.NewRecorder()

	handler.GetOrder(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d; body: %s",
			rec.Code, http.StatusInternalServerError, rec.Body.String())
	}

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}

	var got errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode error response: %v", err)
	}

	if got.Error != http.StatusText(http.StatusInternalServerError) {
		t.Errorf("error = %q, want %q",
			got.Error, http.StatusText(http.StatusInternalServerError))
	}

	if service.getOrderCalls != 1 {
		t.Errorf("GetOrder calls = %d, want 1", service.getOrderCalls)
	}
}

func TestOrderHandler_CreateOrder_NilOrder(t *testing.T) {
	service := &fakeOrderService{
		createResult: &order.CreateOrderResult{
			Order:    nil,
			Replayed: false,
		},
		createErr: nil,
	}
	handler := NewOrderHandler(service)

	body := `{
        "customer_id": 1,
        "items": [
            {"product_id": 1, "quantity": 2}
        ]
    }`

	req := httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "nil-order-test-001")
	rec := httptest.NewRecorder()

	handler.CreateOrder(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d; body: %s",
			rec.Code, http.StatusInternalServerError, rec.Body.String())
	}

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}

	var got errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode error response: %v", err)
	}

	if got.Error != http.StatusText(http.StatusInternalServerError) {
		t.Errorf("error = %q, want %q",
			got.Error, http.StatusText(http.StatusInternalServerError))
	}

	if service.createCalls != 1 {
		t.Errorf("CreateOrder calls = %d, want 1", service.createCalls)
	}
}
