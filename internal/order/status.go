package order

import "fmt"

func validateStatusTransition(current, next OrderStatus) error {
	switch current {
	case OrderStatusPending:
		if next == OrderStatusConfirmed || next == OrderStatusCancelled {
			return nil
		}

	case OrderStatusConfirmed:
		if next == OrderStatusCancelled || next == OrderStatusFulfilled {
			return nil
		}

	case OrderStatusCancelled, OrderStatusFulfilled:
		// Terminal states.
	default:
		return fmt.Errorf("%w: %s", ErrInvalidStatus, current)
	}

	switch next {
	case OrderStatusPending, OrderStatusConfirmed,
		OrderStatusCancelled, OrderStatusFulfilled:
		return fmt.Errorf(
			"%w: %s -> %s",
			ErrInvalidStatusTransition,
			current,
			next,
		)
	default:
		return fmt.Errorf("%w: %s", ErrInvalidStatus, next)
	}
}
