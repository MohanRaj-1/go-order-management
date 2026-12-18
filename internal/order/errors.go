package order

import "errors"

var (
	ErrInvalidOrderID          = errors.New("order ID must be greater than zero")
	ErrInvalidCustomerID       = errors.New("customer ID must be greater than zero")
	ErrInvalidPagination       = errors.New("invalid pagination parameters")
	ErrEmptyOrder              = errors.New("order must contain at least one item")
	ErrInvalidProductID        = errors.New("product ID must be greater than zero")
	ErrInactiveProduct         = errors.New("product is inactive")
	ErrInvalidQuantity         = errors.New("quantity must be greater than zero")
	ErrQuantityOverflow        = errors.New("combined quantity exceeds maximum allowed value")
	ErrNotFound                = errors.New("order not found")
	ErrInvalidStatus           = errors.New("invalid order status")
	ErrInvalidStatusTransition = errors.New("invalid order status transition")
	ErrTotalAmountOverflow     = errors.New("order total amount exceeds maximum allowed value")
	ErrInvalidIdempotencyKey   = errors.New("invalid idempotency key")
)
