package order

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/MohanRaj-1/go-order-management/internal/database"
)

type PostgresIdempotencyRepository struct {
	db database.DBTX
}

var _ IdempotencyRepository = (*PostgresIdempotencyRepository)(nil)

func NewPostgresIdempotencyRepository(
	db database.DBTX,
) *PostgresIdempotencyRepository {
	return &PostgresIdempotencyRepository{db: db}
}

// Claim must run in the order creation transaction so the row lock lasts
// through order creation and completion of the claim.
func (r *PostgresIdempotencyRepository) Claim(
	ctx context.Context,
	customerID int64,
	key string,
	requestHash string,
) (IdempotencyClaim, error) {
	const query = `
        INSERT INTO order_idempotency (customer_id, idempotency_key, request_hash, created_at, expires_at)
        VALUES ($1, $2, $3, statement_timestamp(), statement_timestamp() + INTERVAL '24 hours')
        ON CONFLICT (customer_id, idempotency_key) DO NOTHING
        RETURNING id
    `

	var id int64
	err := r.db.QueryRowContext(ctx, query, customerID, key, requestHash).Scan(&id)
	if err == nil {
		return IdempotencyClaim{Acquired: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return IdempotencyClaim{}, fmt.Errorf("insert idempotency claim for customer ID %d: %w", customerID, err)
	}

	const selectQuery = `
        SELECT request_hash, order_id, expires_at <= statement_timestamp() AS expired
        FROM order_idempotency
        WHERE customer_id = $1
          AND idempotency_key = $2
        FOR UPDATE
    `

	var (
		storedHash string
		orderID    sql.NullInt64
		expired    bool
	)
	err = r.db.QueryRowContext(ctx, selectQuery, customerID, key).Scan(&storedHash, &orderID, &expired)
	if err != nil {
		return IdempotencyClaim{}, fmt.Errorf("lock idempotency claim for customer ID %d: %w", customerID, err)
	}

	if expired {
		const reclaimQuery = `
            UPDATE order_idempotency
            SET request_hash = $3,
                order_id = NULL,
                created_at = statement_timestamp(),
                expires_at = statement_timestamp() + INTERVAL '24 hours'
            WHERE customer_id = $1
              AND idempotency_key = $2
              AND expires_at <= statement_timestamp()
        `
		result, err := r.db.ExecContext(ctx, reclaimQuery, customerID, key, requestHash)
		if err != nil {
			return IdempotencyClaim{}, fmt.Errorf("reclaim expired key for customer ID %d: %w", customerID, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return IdempotencyClaim{}, fmt.Errorf("read reclaim row count for customer ID %d: %w", customerID, err)
		}
		if affected != 1 {
			return IdempotencyClaim{}, fmt.Errorf("reclaim expired key for customer ID %d: expected 1 affected row, got %d", customerID, affected)
		}
		return IdempotencyClaim{Acquired: true}, nil
	}

	if storedHash != requestHash {
		return IdempotencyClaim{}, ErrIdempotencyKeyConflict
	}
	if !orderID.Valid || orderID.Int64 <= 0 {
		return IdempotencyClaim{}, fmt.Errorf(
			"idempotency invariant violated: unexpired claim for customer ID %d has invalid order ID",
			customerID,
		)
	}
	return IdempotencyClaim{Acquired: false, OrderID: orderID.Int64}, nil
}

// Complete links the order and starts the 24-hour retention period in the same transaction as Claim.
func (r *PostgresIdempotencyRepository) Complete(
	ctx context.Context,
	customerID int64,
	key string,
	orderID int64,
) error {
	if err := validateCustomerID(customerID); err != nil {
		return err
	}
	if err := validateOrderID(orderID); err != nil {
		return err
	}

	const query = `
        UPDATE order_idempotency
        SET order_id = $3,
            created_at = statement_timestamp(),
            expires_at = statement_timestamp() + INTERVAL '24 hours'
        WHERE customer_id = $1
          AND idempotency_key = $2
          AND order_id IS NULL
          AND EXISTS (
              SELECT 1 FROM orders
              WHERE id = $3 AND customer_id = $1
          )
    `
	result, err := r.db.ExecContext(ctx, query, customerID, key, orderID)
	if err != nil {
		return fmt.Errorf("complete idempotency claim for customer ID %d: %w", customerID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read completion row count for customer ID %d: %w", customerID, err)
	}
	if affected != 1 {
		return fmt.Errorf("complete idempotency claim for customer ID %d: expected 1 affected row, got %d", customerID, affected)
	}
	return nil
}
