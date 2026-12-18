package order

import (
	"fmt"
	"math"
	"strings"
)

const (
	DefaultOrderPageSize = 20
	MaxOrderPageSize     = 100
)

func validatePagination(limit, offset int) error {
	if limit <= 0 || limit > MaxOrderPageSize {
		return ErrInvalidPagination
	}

	if offset < 0 {
		return ErrInvalidPagination
	}

	return nil
}

func validateOrderID(orderID int64) error {
	if orderID <= 0 {
		return ErrInvalidOrderID
	}

	return nil
}

func validateCustomerID(customerID int64) error {
	if customerID <= 0 {
		return ErrInvalidCustomerID
	}

	return nil
}

func normalizeItems(items []OrderItemInput) ([]OrderItemInput, error) {
	if len(items) == 0 {
		return nil, ErrEmptyOrder
	}

	normalized := make([]OrderItemInput, 0, len(items))
	productIndexes := make(map[int64]int, len(items))

	for i, item := range items {
		if item.ProductID <= 0 {
			return nil, fmt.Errorf(
				"item at index %d: %w",
				i,
				ErrInvalidProductID,
			)
		}

		if item.Quantity <= 0 {
			return nil, fmt.Errorf(
				"item at index %d: %w",
				i,
				ErrInvalidQuantity,
			)
		}

		existingIndex, exists := productIndexes[item.ProductID]

		if !exists {
			productIndexes[item.ProductID] = len(normalized)
			normalized = append(normalized, item)
			continue
		}

		existingQuantity := normalized[existingIndex].Quantity

		if existingQuantity > math.MaxInt32-item.Quantity {
			return nil, fmt.Errorf(
				"combined quantity for product ID %d: %w",
				item.ProductID,
				ErrQuantityOverflow,
			)
		}

		normalized[existingIndex].Quantity += item.Quantity
	}

	return normalized, nil
}

func validateIdempotencyKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return ErrInvalidIdempotencyKey
	}
	if len(key) > 255 {
		return ErrInvalidIdempotencyKey
	}
	return nil
}
