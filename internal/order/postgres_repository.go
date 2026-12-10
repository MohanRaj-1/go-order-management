package order

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"

	"github.com/MohanRaj-1/go-order-management/internal/database"
	"github.com/jackc/pgx/v5/pgtype"
)

type PostgresRepository struct {
	db database.DBTX
}

var _ Repository = (*PostgresRepository)(nil)

func NewPostgresRepository(db database.DBTX) *PostgresRepository {
	return &PostgresRepository{db: db}
}

func (r *PostgresRepository) Create(ctx context.Context, order *Order) error {
	if order == nil {
		return errors.New("create order: order cannot be nil")
	}

	const orderQuery = `
        INSERT INTO orders (customer_id, status, total_amount)
        VALUES ($1, $2, $3)
        RETURNING id, created_at, updated_at
    `

	totalAmount := pgtype.Numeric{
		Int:   big.NewInt(order.TotalAmount),
		Exp:   -2,
		Valid: true,
	}

	err := r.db.QueryRowContext(
		ctx,
		orderQuery,
		order.CustomerID,
		order.Status,
		totalAmount,
	).Scan(
		&order.ID,
		&order.CreatedAt,
		&order.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf(
			"create order for customer ID %d: %w",
			order.CustomerID,
			err,
		)
	}

	const itemQuery = `
        INSERT INTO order_items (
            order_id,
            product_id,
            quantity,
            unit_price
        )
        VALUES ($1, $2, $3, $4)
        RETURNING id, created_at, updated_at
    `

	for i := range order.Items {
		item := &order.Items[i]

		unitPrice := pgtype.Numeric{
			Int:   big.NewInt(item.UnitPrice),
			Exp:   -2,
			Valid: true,
		}

		err := r.db.QueryRowContext(
			ctx,
			itemQuery,
			order.ID,
			item.ProductID,
			item.Quantity,
			unitPrice,
		).Scan(
			&item.ID,
			&item.CreatedAt,
			&item.UpdatedAt,
		)
		if err != nil {
			return fmt.Errorf(
				"create order item for product ID %d: %w",
				item.ProductID,
				err,
			)
		}

		item.OrderID = order.ID
	}

	return nil
}

func (r *PostgresRepository) GetByID(
	ctx context.Context,
	orderID int64,
) (*Order, error) {
	return r.getByID(ctx, orderID, false)
}

// GetByIDForUpdate must be called on a repository constructed with a transaction.
func (r *PostgresRepository) GetByIDForUpdate(
	ctx context.Context,
	orderID int64,
) (*Order, error) {
	return r.getByID(ctx, orderID, true)
}

func (r *PostgresRepository) getByID(
	ctx context.Context,
	orderID int64,
	forUpdate bool,
) (*Order, error) {
	orderQuery := `
        SELECT
            id,
            customer_id,
            status,
            (total_amount * 100)::bigint,
            created_at,
            updated_at
        FROM orders
        WHERE id = $1
    `
	if forUpdate {
		orderQuery += " FOR UPDATE"
	}

	var result Order

	err := r.db.QueryRowContext(ctx, orderQuery, orderID).Scan(
		&result.ID,
		&result.CustomerID,
		&result.Status,
		&result.TotalAmount,
		&result.CreatedAt,
		&result.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("get order by ID %d: %w", orderID, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get order by ID %d: %w", orderID, err)
	}

	const itemsQuery = `
        SELECT
            id,
            order_id,
            product_id,
            quantity,
            (unit_price * 100)::bigint,
            created_at,
            updated_at
        FROM order_items
        WHERE order_id = $1
        ORDER BY id
    `

	rows, err := r.db.QueryContext(ctx, itemsQuery, orderID)
	if err != nil {
		return nil, fmt.Errorf("get items for order ID %d: %w", orderID, err)
	}
	defer rows.Close()

	result.Items = make([]OrderItem, 0)

	for rows.Next() {
		var item OrderItem

		if err := rows.Scan(
			&item.ID,
			&item.OrderID,
			&item.ProductID,
			&item.Quantity,
			&item.UnitPrice,
			&item.CreatedAt,
			&item.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan item for order ID %d: %w", orderID, err)
		}

		result.Items = append(result.Items, item)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate items for order ID %d: %w", orderID, err)
	}

	return &result, nil
}

func (r *PostgresRepository) ListByCustomerID(
	ctx context.Context,
	customerID int64,
	limit int,
	offset int,
) ([]OrderSummary, int64, error) {
	const countQuery = `
        SELECT COUNT(*)
        FROM orders
        WHERE customer_id = $1
    `

	var total int64
	if err := r.db.QueryRowContext(ctx, countQuery, customerID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count orders for customer ID %d: %w", customerID, err)
	}

	const pageQuery = `
        SELECT
            o.id,
            o.customer_id,
            o.status,
            (o.total_amount * 100)::bigint AS total_amount,
            COUNT(oi.id)::int AS item_count,
            o.created_at,
            o.updated_at
        FROM orders o
        LEFT JOIN order_items oi ON oi.order_id = o.id
        WHERE o.customer_id = $1
        GROUP BY o.id
        ORDER BY o.created_at DESC, o.id DESC
        LIMIT $2 OFFSET $3
    `

	rows, err := r.db.QueryContext(ctx, pageQuery, customerID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list orders for customer ID %d: %w", customerID, err)
	}
	defer rows.Close()

	summaries := make([]OrderSummary, 0)
	for rows.Next() {
		var summary OrderSummary

		if err := rows.Scan(
			&summary.ID,
			&summary.CustomerID,
			&summary.Status,
			&summary.TotalAmount,
			&summary.ItemCount,
			&summary.CreatedAt,
			&summary.UpdatedAt,
		); err != nil {
			return nil, 0, fmt.Errorf("scan order summary for customer ID %d: %w", customerID, err)
		}

		summaries = append(summaries, summary)
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate orders for customer ID %d: %w", customerID, err)
	}

	return summaries, total, nil
}

func (r *PostgresRepository) UpdateStatus(
	ctx context.Context,
	orderID int64,
	status OrderStatus,
) error {
	const query = `
        UPDATE orders
        SET status = $1,
            updated_at = CURRENT_TIMESTAMP
        WHERE id = $2
        RETURNING id
    `

	var updatedID int64
	err := r.db.QueryRowContext(ctx, query, status, orderID).Scan(&updatedID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("update status for order ID %d: %w: %w", orderID, ErrNotFound, err)
	}
	if err != nil {
		return fmt.Errorf("update status for order ID %d: %w", orderID, err)
	}

	return nil
}
