package order

import "context"

type Repository interface {
	Create(ctx context.Context, order *Order) error

	GetByID(ctx context.Context, orderID int64) (*Order, error)

	// GetByIDForUpdate locks the order row until the enclosing transaction ends.
	GetByIDForUpdate(ctx context.Context, orderID int64) (*Order, error)

	ListByCustomerID(
		ctx context.Context,
		customerID int64,
		limit int,
		offset int,
	) ([]OrderSummary, int64, error)

	UpdateStatus(
		ctx context.Context,
		orderID int64,
		status OrderStatus,
	) error
}
