package order

import (
	"context"
	"errors"
)

type IdempotencyRepository interface {
	Claim(
		ctx context.Context,
		customerID int64,
		key string,
		requestHash string,
	) (IdempotencyClaim, error)

	Complete(
		ctx context.Context,
		customerID int64,
		key string,
		orderID int64,
	) error
}

type IdempotencyClaim struct {
	Acquired bool
	OrderID  int64
}

var ErrIdempotencyKeyConflict = errors.New(
	"idempotency key already used with a different request",
)
