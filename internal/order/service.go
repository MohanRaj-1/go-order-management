package order

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"math"
	"slices"

	"github.com/MohanRaj-1/go-order-management/internal/customer"
	"github.com/MohanRaj-1/go-order-management/internal/database"
	"github.com/MohanRaj-1/go-order-management/internal/inventory"
	"github.com/MohanRaj-1/go-order-management/internal/product"
)

type Service struct {
	db                 *sql.DB
	transactionManager *database.TransactionManager
}

type CreateOrderResult struct {
	Order    *Order
	Replayed bool
}

func NewService(
	db *sql.DB,
	transactionManager *database.TransactionManager,
) *Service {
	return &Service{
		db:                 db,
		transactionManager: transactionManager,
	}
}

func (s *Service) CreateOrder(
	ctx context.Context,
	customerID int64,
	items []OrderItemInput,
	idempotencyKey string,
) (*CreateOrderResult, error) {
	if err := validateIdempotencyKey(idempotencyKey); err != nil {
		return nil, err
	}

	if err := validateCustomerID(customerID); err != nil {
		return nil, err
	}

	normalizedItems, err := normalizeItems(items)
	if err != nil {
		return nil, err
	}

	requestHash, err := fingerprintRequest(customerID, normalizedItems)
	if err != nil {
		return nil, fmt.Errorf("fingerprint order request: %w", err)
	}

	var createResult *CreateOrderResult
	if err := s.transactionManager.WithinTransaction(
		ctx,
		func(tx *sql.Tx) error {
			customerRepository := customer.NewPostgresRepository(tx)

			if _, err := customerRepository.GetByID(ctx, customerID); err != nil {
				return fmt.Errorf(
					"validate customer ID %d: %w",
					customerID,
					err,
				)
			}

			idempotencyRepository := NewPostgresIdempotencyRepository(tx)
			claim, err := idempotencyRepository.Claim(
				ctx,
				customerID,
				idempotencyKey,
				requestHash,
			)
			if err != nil {
				return fmt.Errorf("claim idempotency key: %w", err)
			}

			orderRepository := NewPostgresRepository(tx)
			if !claim.Acquired {
				existingOrder, err := orderRepository.GetByID(ctx, claim.OrderID)
				if err != nil {
					return fmt.Errorf("retrieve order for idempotency key: %w", err)
				}

				createResult = &CreateOrderResult{
					Order:    existingOrder,
					Replayed: true,
				}
				return nil
			}

			productRepository := product.NewPostgresRepository(tx)
			orderItems := make([]OrderItem, 0, len(normalizedItems))
			for _, item := range normalizedItems {
				productRecord, err := productRepository.GetByID(ctx, item.ProductID)
				if err != nil {
					return fmt.Errorf("get product ID %d: %w", item.ProductID, err)
				}
				if productRecord.Status != product.ProductStatusActive {
					return fmt.Errorf("product ID %d: %w", item.ProductID, ErrInactiveProduct)
				}

				orderItems = append(orderItems, OrderItem{
					ProductID: item.ProductID,
					Quantity:  item.Quantity,
					UnitPrice: productRecord.Price,
				})
			}

			var totalAmount int64
			for _, item := range orderItems {
				quantity := int64(item.Quantity)
				if item.UnitPrice > math.MaxInt64/quantity {
					return fmt.Errorf("line total for product ID %d: %w", item.ProductID, ErrTotalAmountOverflow)
				}
				lineTotal := item.UnitPrice * quantity
				if lineTotal > math.MaxInt64-totalAmount {
					return fmt.Errorf("adding product ID %d to order total: %w", item.ProductID, ErrTotalAmountOverflow)
				}
				totalAmount += lineTotal
			}

			inventoryRepository := inventory.NewPostgresRepository(tx)
			inventoryItems := sortItemsByProductID(orderItems)
			for _, item := range inventoryItems {
				if err := inventoryRepository.Reserve(ctx, item.ProductID, item.Quantity); err != nil {
					return fmt.Errorf("reserve inventory for product ID %d: %w", item.ProductID, err)
				}
			}

			createdOrder := &Order{
				CustomerID:  customerID,
				Status:      OrderStatusPending,
				TotalAmount: totalAmount,
				Items:       orderItems,
			}
			if err := orderRepository.Create(ctx, createdOrder); err != nil {
				return fmt.Errorf("persist order: %w", err)
			}

			if err := idempotencyRepository.Complete(
				ctx,
				customerID,
				idempotencyKey,
				createdOrder.ID,
			); err != nil {
				return fmt.Errorf("complete idempotency claim: %w", err)
			}

			createResult = &CreateOrderResult{
				Order: createdOrder,
			}
			return nil
		},
	); err != nil {
		return nil, fmt.Errorf("create order: %w", err)
	}

	return createResult, nil
}

func (s *Service) GetOrder(ctx context.Context, orderID int64) (*Order, error) {
	if err := validateOrderID(orderID); err != nil {
		return nil, err
	}

	repository := NewPostgresRepository(s.db)
	result, err := repository.GetByID(ctx, orderID)
	if err != nil {
		return nil, fmt.Errorf("get order ID %d: %w", orderID, err)
	}

	return result, nil
}

func (s *Service) ListCustomerOrders(
	ctx context.Context,
	customerID int64,
	limit int,
	offset int,
) ([]OrderSummary, int64, error) {
	if err := validateCustomerID(customerID); err != nil {
		return nil, 0, err
	}

	if err := validatePagination(limit, offset); err != nil {
		return nil, 0, err
	}

	customerRepository := customer.NewPostgresRepository(s.db)
	if _, err := customerRepository.GetByID(ctx, customerID); err != nil {
		return nil, 0, fmt.Errorf("get customer ID %d: %w", customerID, err)
	}

	repository := NewPostgresRepository(s.db)
	orders, total, err := repository.ListByCustomerID(ctx, customerID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list orders for customer ID %d: %w", customerID, err)
	}

	return orders, total, nil
}

func (s *Service) UpdateOrderStatus(
	ctx context.Context,
	orderID int64,
	nextStatus OrderStatus,
) error {
	if err := validateOrderID(orderID); err != nil {
		return err
	}

	if err := s.transactionManager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		orderRepository := NewPostgresRepository(tx)
		currentOrder, err := orderRepository.GetByIDForUpdate(ctx, orderID)
		if err != nil {
			return fmt.Errorf("load order ID %d for update: %w", orderID, err)
		}

		if err := validateStatusTransition(currentOrder.Status, nextStatus); err != nil {
			return fmt.Errorf("validate status transition for order ID %d: %w", orderID, err)
		}

		if nextStatus == OrderStatusCancelled {
			inventoryRepository := inventory.NewPostgresRepository(tx)
			inventoryItems := sortItemsByProductID(currentOrder.Items)
			for _, item := range inventoryItems {
				if err := inventoryRepository.Release(ctx, item.ProductID, item.Quantity); err != nil {
					return fmt.Errorf("release inventory for product ID %d: %w", item.ProductID, err)
				}
			}
		}

		if err := orderRepository.UpdateStatus(ctx, orderID, nextStatus); err != nil {
			return fmt.Errorf("persist status %s for order ID %d: %w", nextStatus, orderID, err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("update status for order ID %d: %w", orderID, err)
	}
	return nil
}

// sortItemsByProductID returns a sorted copy for acquiring inventory locks.
func sortItemsByProductID(items []OrderItem) []OrderItem {
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b OrderItem) int {
		return cmp.Compare(a.ProductID, b.ProductID)
	})
	return sorted
}
