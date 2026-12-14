package order

import (
	"errors"
	"testing"
)

func TestValidateStatusTransition(t *testing.T) {
	tests := []struct {
		current OrderStatus
		next    OrderStatus
		wantErr error
	}{
		{OrderStatusPending, OrderStatusPending, ErrInvalidStatusTransition},
		{OrderStatusPending, OrderStatusConfirmed, nil},
		{OrderStatusPending, OrderStatusCancelled, nil},
		{OrderStatusPending, OrderStatusFulfilled, ErrInvalidStatusTransition},
		{OrderStatusConfirmed, OrderStatusPending, ErrInvalidStatusTransition},
		{OrderStatusConfirmed, OrderStatusConfirmed, ErrInvalidStatusTransition},
		{OrderStatusConfirmed, OrderStatusCancelled, nil},
		{OrderStatusConfirmed, OrderStatusFulfilled, nil},
		{OrderStatusCancelled, OrderStatusPending, ErrInvalidStatusTransition},
		{OrderStatusCancelled, OrderStatusConfirmed, ErrInvalidStatusTransition},
		{OrderStatusCancelled, OrderStatusCancelled, ErrInvalidStatusTransition},
		{OrderStatusCancelled, OrderStatusFulfilled, ErrInvalidStatusTransition},
		{OrderStatusFulfilled, OrderStatusPending, ErrInvalidStatusTransition},
		{OrderStatusFulfilled, OrderStatusConfirmed, ErrInvalidStatusTransition},
		{OrderStatusFulfilled, OrderStatusCancelled, ErrInvalidStatusTransition},
		{OrderStatusFulfilled, OrderStatusFulfilled, ErrInvalidStatusTransition},
		{"UNKNOWN", OrderStatusConfirmed, ErrInvalidStatus},
		{OrderStatusPending, "UNKNOWN", ErrInvalidStatus},
	}

	for _, tt := range tests {
		t.Run(string(tt.current)+"_to_"+string(tt.next), func(t *testing.T) {
			err := validateStatusTransition(tt.current, tt.next)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("got error %v, want %v", err, tt.wantErr)
			}
		})
	}
}
