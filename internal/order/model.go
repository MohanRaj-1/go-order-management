package order

import "time"

type OrderStatus string

const (
	OrderStatusPending   OrderStatus = "PENDING"
	OrderStatusConfirmed OrderStatus = "CONFIRMED"
	OrderStatusCancelled OrderStatus = "CANCELLED"
	OrderStatusFulfilled OrderStatus = "FULFILLED"
)

type Order struct {
	ID          int64
	CustomerID  int64
	Status      OrderStatus
	TotalAmount int64 // Amount in paise
	Items       []OrderItem
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type OrderSummary struct {
	ID          int64
	CustomerID  int64
	Status      OrderStatus
	TotalAmount int64 // Amount in paise
	ItemCount   int
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type OrderItem struct {
	ID        int64
	OrderID   int64
	ProductID int64
	Quantity  int32
	UnitPrice int64 // Price snapshot in paise
	CreatedAt time.Time
	UpdatedAt time.Time
}

type OrderItemInput struct {
	ProductID int64
	Quantity  int32
}
