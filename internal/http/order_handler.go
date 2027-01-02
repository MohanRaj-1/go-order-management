package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/MohanRaj-1/go-order-management/internal/customer"
	"github.com/MohanRaj-1/go-order-management/internal/inventory"
	"github.com/MohanRaj-1/go-order-management/internal/order"
	"github.com/MohanRaj-1/go-order-management/internal/product"
)

type OrderService interface {
	CreateOrder(
		ctx context.Context,
		customerID int64,
		items []order.OrderItemInput,
		idempotencyKey string,
	) (*order.CreateOrderResult, error)

	GetOrder(ctx context.Context, orderID int64) (*order.Order, error)

	ListCustomerOrders(
		ctx context.Context,
		customerID int64,
		limit int,
		offset int,
	) ([]order.OrderSummary, int64, error)

	UpdateOrderStatus(
		ctx context.Context,
		orderID int64,
		nextStatus order.OrderStatus,
	) error
}

type OrderHandler struct {
	service OrderService
}

func NewOrderHandler(service OrderService) *OrderHandler {
	return &OrderHandler{
		service: service,
	}
}

type createOrderRequest struct {
	CustomerID int64              `json:"customer_id"`
	Items      []orderItemRequest `json:"items"`
}

type updateOrderStatusRequest struct {
	Status order.OrderStatus `json:"status"`
}

type orderItemRequest struct {
	ProductID int64 `json:"product_id"`
	Quantity  int32 `json:"quantity"`
}

type orderResponse struct {
	ID          int64               `json:"id"`
	CustomerID  int64               `json:"customer_id"`
	Status      order.OrderStatus   `json:"status"`
	TotalAmount int64               `json:"total_amount"`
	Items       []orderItemResponse `json:"items"`
	CreatedAt   time.Time           `json:"created_at"`
	UpdatedAt   time.Time           `json:"updated_at"`
}

type orderItemResponse struct {
	ID        int64 `json:"id"`
	ProductID int64 `json:"product_id"`
	Quantity  int32 `json:"quantity"`
	UnitPrice int64 `json:"unit_price"`
}

type orderSummaryResponse struct {
	ID          int64             `json:"id"`
	CustomerID  int64             `json:"customer_id"`
	Status      order.OrderStatus `json:"status"`
	TotalAmount int64             `json:"total_amount"`
	ItemCount   int               `json:"item_count"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

type listCustomerOrdersResponse struct {
	Orders []orderSummaryResponse `json:"orders"`
	Total  int64                  `json:"total"`
	Limit  int                    `json:"limit"`
	Offset int                    `json:"offset"`
}

func toOrderResponse(o *order.Order) orderResponse {
	items := make([]orderItemResponse, len(o.Items))
	for i, item := range o.Items {
		items[i] = orderItemResponse{
			ID:        item.ID,
			ProductID: item.ProductID,
			Quantity:  item.Quantity,
			UnitPrice: item.UnitPrice,
		}
	}

	return orderResponse{
		ID:          o.ID,
		CustomerID:  o.CustomerID,
		Status:      o.Status,
		TotalAmount: o.TotalAmount,
		Items:       items,
		CreatedAt:   o.CreatedAt,
		UpdatedAt:   o.UpdatedAt,
	}
}

func (h *OrderHandler) CreateOrder(w http.ResponseWriter, r *http.Request) {
	idempotencyKey := r.Header.Get("Idempotency-Key")
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 255 {
		writeJSON(w, http.StatusBadRequest, errorResponse{
			Error: "invalid or missing Idempotency-Key header",
		})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	var req *createOrderRequest
	var maxBytesErr *http.MaxBytesError
	if err := decoder.Decode(&req); err != nil || req == nil {
		if errors.As(err, &maxBytesErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{Error: "request body too large"})
			return
		}

		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid JSON request body"})
		return
	}

	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if errors.As(err, &maxBytesErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{Error: "request body too large"})
			return
		}

		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "request body must contain a single JSON value"})
		return
	}

	items := make([]order.OrderItemInput, len(req.Items))
	for i, item := range req.Items {
		items[i] = order.OrderItemInput{ProductID: item.ProductID, Quantity: item.Quantity}
	}

	result, err := h.service.CreateOrder(
		r.Context(),
		req.CustomerID,
		items,
		idempotencyKey,
	)
	if err != nil {
		writeOrderError(w, err)
		return
	}

	if result == nil || result.Order == nil {
		writeJSON(w, http.StatusInternalServerError,
			errorResponse{Error: http.StatusText(http.StatusInternalServerError)})
		return
	}

	status := http.StatusCreated
	if result.Replayed {
		status = http.StatusOK
	}

	if err := writeJSON(w, status, toOrderResponse(result.Order)); err != nil {
		return
	}
}

func (h *OrderHandler) GetOrder(w http.ResponseWriter, r *http.Request) {
	orderID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || orderID <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid order ID"})
		return
	}

	result, err := h.service.GetOrder(r.Context(), orderID)
	if err != nil {
		writeOrderError(w, err)
		return
	}

	if result == nil {
		writeJSON(w, http.StatusInternalServerError,
			errorResponse{Error: http.StatusText(http.StatusInternalServerError)})
		return
	}

	if err := writeJSON(w, http.StatusOK, toOrderResponse(result)); err != nil {
		return
	}
}

func (h *OrderHandler) ListCustomerOrders(w http.ResponseWriter, r *http.Request) {
	customerID, err := strconv.ParseInt(r.PathValue("customerID"), 10, 64)
	if err != nil || customerID <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid customer ID"})
		return
	}

	query := r.URL.Query()
	limit := order.DefaultOrderPageSize
	if query.Has("limit") {
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid limit"})
			return
		}
	}

	offset := 0
	if query.Has("offset") {
		offset, err = strconv.Atoi(query.Get("offset"))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid offset"})
			return
		}
	}

	orders, total, err := h.service.ListCustomerOrders(r.Context(), customerID, limit, offset)
	if err != nil {
		writeOrderError(w, err)
		return
	}

	summaries := make([]orderSummaryResponse, len(orders))
	for i, item := range orders {
		summaries[i] = orderSummaryResponse{
			ID:          item.ID,
			CustomerID:  item.CustomerID,
			Status:      item.Status,
			TotalAmount: item.TotalAmount,
			ItemCount:   item.ItemCount,
			CreatedAt:   item.CreatedAt,
			UpdatedAt:   item.UpdatedAt,
		}
	}

	writeJSON(w, http.StatusOK, listCustomerOrdersResponse{
		Orders: summaries,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	})
}

func (h *OrderHandler) UpdateOrderStatus(w http.ResponseWriter, r *http.Request) {
	orderID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || orderID <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid order ID"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	var req *updateOrderStatusRequest
	var maxBytesErr *http.MaxBytesError
	if err := decoder.Decode(&req); err != nil || req == nil {
		if errors.As(err, &maxBytesErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{Error: "request body too large"})
			return
		}

		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid JSON request body"})
		return
	}

	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if errors.As(err, &maxBytesErr) {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{Error: "request body too large"})
			return
		}

		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "request body must contain a single JSON value"})
		return
	}

	if err := h.service.UpdateOrderStatus(r.Context(), orderID, req.Status); err != nil {
		writeOrderError(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeOrderError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	var message string

	switch {
	case errors.Is(err, order.ErrInvalidOrderID):
		message = "invalid order ID"
	case errors.Is(err, order.ErrNotFound):
		status = http.StatusNotFound
		message = "order not found"
	case errors.Is(err, order.ErrInvalidCustomerID):
		message = "invalid customer ID"
	case errors.Is(err, order.ErrInvalidIdempotencyKey):
		message = "invalid idempotency key"
	case errors.Is(err, order.ErrInvalidPagination):
		message = "invalid pagination parameters"
	case errors.Is(err, order.ErrEmptyOrder):
		message = "order must contain at least one item"
	case errors.Is(err, order.ErrInvalidProductID):
		message = "invalid product ID"
	case errors.Is(err, order.ErrInvalidQuantity):
		message = "invalid item quantity"
	case errors.Is(err, order.ErrQuantityOverflow):
		message = "combined item quantity is too large"
	case errors.Is(err, order.ErrTotalAmountOverflow):
		message = "order total is too large"
	case errors.Is(err, customer.ErrNotFound):
		status = http.StatusNotFound
		message = "customer not found"
	case errors.Is(err, product.ErrNotFound):
		status = http.StatusNotFound
		message = "product not found"
	case errors.Is(err, order.ErrInactiveProduct):
		status = http.StatusConflict
		message = "product is inactive"
	case errors.Is(err, order.ErrIdempotencyKeyConflict):
		status = http.StatusConflict
		message = "idempotency key already used with a different request"
	case errors.Is(err, inventory.ErrInsufficientStock):
		status = http.StatusConflict
		message = "insufficient available stock"
	case errors.Is(err, order.ErrInvalidStatus):
		message = "invalid order status"
	case errors.Is(err, order.ErrInvalidStatusTransition):
		status = http.StatusConflict
		message = "invalid order status transition"
	default:
		status = http.StatusInternalServerError
		message = http.StatusText(status)
	}

	writeJSON(w, status, errorResponse{Error: message})
}
