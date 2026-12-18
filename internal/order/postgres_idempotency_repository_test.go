package order

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MohanRaj-1/go-order-management/internal/database"
)

func TestPostgresIdempotencyRepository_Claim_NewKey_Rollback(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, _ := createOrderTestFixtures(t, db)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const key = "new-order"
	hash := strings.Repeat("a", 64)
	errRollback := errors.New("simulate order creation failure")
	manager := database.NewTransactionManager(db)
	err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		repo := NewPostgresIdempotencyRepository(tx)
		claim, err := repo.Claim(ctx, customerID, key, hash)
		if err != nil {
			return err
		}
		if !claim.Acquired || claim.OrderID != 0 {
			return fmt.Errorf("got claim %+v, want Acquired=true and OrderID=0", claim)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("expected rollback error %v, got %v", errRollback, err)
	}

	var exists bool
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM order_idempotency
			WHERE customer_id = $1 AND idempotency_key = $2
		)
	`, customerID, key).Scan(&exists)
	if err != nil {
		t.Fatalf("check claim after rollback: %v", err)
	}
	if exists {
		t.Error("idempotency claim still exists after rollback")
	}
}

func createCompletedOrderClaim(
	t *testing.T, ctx context.Context, manager *database.TransactionManager,
	customerID, productID int64, key, hash string,
) int64 {
	t.Helper()
	testOrder := &Order{
		CustomerID:  customerID,
		Status:      OrderStatusPending,
		TotalAmount: 2500,
		Items: []OrderItem{
			{ProductID: productID, Quantity: 1, UnitPrice: 2500},
		},
	}

	err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		claims := NewPostgresIdempotencyRepository(tx)
		orders := NewPostgresRepository(tx)

		claim, err := claims.Claim(ctx, customerID, key, hash)
		if err != nil {
			return err
		}
		if !claim.Acquired || claim.OrderID != 0 {
			return fmt.Errorf("got claim %+v, want Acquired=true and OrderID=0", claim)
		}
		if err := orders.Create(ctx, testOrder); err != nil {
			return err
		}
		return claims.Complete(ctx, customerID, key, testOrder.ID)
	})
	if err != nil {
		t.Fatalf("create order and complete claim: %v", err)
	}
	return testOrder.ID
}

func TestPostgresIdempotencyRepository_Claim_NewKey_Complete(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const key = "new-order"
	hash := strings.Repeat("a", 64)
	manager := database.NewTransactionManager(db)
	createdID := createCompletedOrderClaim(t, ctx, manager, customerID, productIDs[0], key, hash)

	var orderCount int
	err := db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM orders
		WHERE id = $1 AND customer_id = $2
	`, createdID, customerID).Scan(&orderCount)
	if err != nil {
		t.Fatalf("check persisted order: %v", err)
	}
	if orderCount != 1 {
		t.Errorf("got %d matching orders, want 1", orderCount)
	}

	var storedHash string
	var orderID int64
	var createdAt, expiresAt time.Time
	err = db.QueryRowContext(ctx, `
		SELECT request_hash, order_id, created_at, expires_at
		FROM order_idempotency
		WHERE customer_id = $1 AND idempotency_key = $2
	`, customerID, key).Scan(&storedHash, &orderID, &createdAt, &expiresAt)
	if err != nil {
		t.Fatalf("read completed claim: %v", err)
	}
	if storedHash != hash {
		t.Errorf("got request_hash %q, want %q", storedHash, hash)
	}
	if orderID != createdID {
		t.Errorf("got order_id %d, want %d", orderID, createdID)
	}
	if !expiresAt.After(createdAt) {
		t.Errorf("expected expires_at %v after created_at %v", expiresAt, createdAt)
	}
}

func TestPostgresIdempotencyRepository_Claim_ExistingKey_SameHash(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const key = "order-abc"
	hash := strings.Repeat("a", 64)
	manager := database.NewTransactionManager(db)
	originalID := createCompletedOrderClaim(t, ctx, manager, customerID, productIDs[0], key, hash)

	err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		claim, err := NewPostgresIdempotencyRepository(tx).Claim(ctx, customerID, key, hash)
		if err != nil {
			return err
		}
		if claim.Acquired || claim.OrderID != originalID {
			return fmt.Errorf("got replay %+v, want Acquired=false and OrderID=%d", claim, originalID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("replay completed claim: %v", err)
	}

	var claimCount, orderCount int
	err = db.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM order_idempotency WHERE customer_id = $1),
		       (SELECT COUNT(*) FROM orders WHERE customer_id = $1)
	`, customerID).Scan(&claimCount, &orderCount)
	if err != nil {
		t.Fatalf("count claims and orders after replay: %v", err)
	}
	if claimCount != 1 || orderCount != 1 {
		t.Errorf("got %d claims and %d orders after replay, want one of each", claimCount, orderCount)
	}

	var linkedOrderID int64
	err = db.QueryRowContext(ctx, `
		SELECT o.id
		FROM order_idempotency AS i
		JOIN orders AS o ON o.id = i.order_id AND o.customer_id = i.customer_id
		WHERE i.customer_id = $1 AND i.idempotency_key = $2
	`, customerID, key).Scan(&linkedOrderID)
	if err != nil {
		t.Fatalf("read order linked to replayed key: %v", err)
	}
	if linkedOrderID != originalID {
		t.Errorf("replayed key links to order %d, want %d", linkedOrderID, originalID)
	}
}

func TestPostgresIdempotencyRepository_Claim_ExistingKey_DifferentHash(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const key = "order-abc"
	originalHash := strings.Repeat("a", 64)
	differentHash := strings.Repeat("b", 64)

	manager := database.NewTransactionManager(db)
	originalID := createCompletedOrderClaim(
		t, ctx, manager, customerID, productIDs[0], key, originalHash,
	)

	err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		_, err := NewPostgresIdempotencyRepository(tx).Claim(
			ctx, customerID, key, differentHash,
		)
		return err
	})

	if !errors.Is(err, ErrIdempotencyKeyConflict) {
		t.Fatalf(
			"got error %v, want %v",
			err,
			ErrIdempotencyKeyConflict,
		)
	}

	var storedHash string
	var storedOrderID int64

	err = db.QueryRowContext(ctx, `
		SELECT request_hash, order_id
		FROM order_idempotency
		WHERE customer_id = $1 AND idempotency_key = $2
	`, customerID, key).Scan(&storedHash, &storedOrderID)
	if err != nil {
		t.Fatalf("read original claim: %v", err)
	}

	if storedHash != originalHash {
		t.Errorf("got hash %q, want original hash %q", storedHash, originalHash)
	}
	if storedOrderID != originalID {
		t.Errorf("got order ID %d, want original order ID %d", storedOrderID, originalID)
	}
}

func TestPostgresIdempotencyRepository_Claim_ExpiredKey_Reclaim(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const key = "order-abc"
	originalHash := strings.Repeat("a", 64)
	newHash := strings.Repeat("b", 64)
	manager := database.NewTransactionManager(db)
	originalID := createCompletedOrderClaim(
		t, ctx, manager, customerID, productIDs[0], key, originalHash,
	)

	var originalClaimID int64
	err := db.QueryRowContext(ctx, `
		UPDATE order_idempotency
		SET created_at = statement_timestamp() - INTERVAL '26 hours',
		    expires_at = statement_timestamp() - INTERVAL '2 hours'
		WHERE customer_id = $1 AND idempotency_key = $2
		RETURNING id
	`, customerID, key).Scan(&originalClaimID)
	if err != nil {
		t.Fatalf("expire original claim: %v", err)
	}

	newID := createCompletedOrderClaim(
		t, ctx, manager, customerID, productIDs[1], key, newHash,
	)
	if newID == originalID {
		t.Fatalf("expected a new order, got original order ID %d", originalID)
	}

	var claimID, orderID int64
	var storedHash string
	var createdAt, expiresAt time.Time
	var active bool
	err = db.QueryRowContext(ctx, `
		SELECT id, request_hash, order_id, created_at, expires_at, expires_at > statement_timestamp()
		FROM order_idempotency
		WHERE customer_id = $1 AND idempotency_key = $2
	`, customerID, key).Scan(&claimID, &storedHash, &orderID, &createdAt, &expiresAt, &active)
	if err != nil {
		t.Fatalf("read reclaimed claim: %v", err)
	}
	if claimID != originalClaimID {
		t.Errorf("got claim ID %d, want original claim ID %d", claimID, originalClaimID)
	}
	if storedHash != newHash || orderID != newID {
		t.Errorf("got hash %q and order ID %d, want %q and %d", storedHash, orderID, newHash, newID)
	}
	if !active {
		t.Error("expected reclaimed claim to be active")
	}
	if diff := expiresAt.Sub(createdAt); diff < 24*time.Hour-time.Millisecond ||
		diff > 24*time.Hour+time.Millisecond {
		t.Errorf("expected a 24-hour retention period, got %v", diff)
	}

	var totalCount, originalCount, newCount int
	err = db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE id = $2),
		       COUNT(*) FILTER (WHERE id = $3)
		FROM orders
		WHERE customer_id = $1
	`, customerID, originalID, newID).Scan(&totalCount, &originalCount, &newCount)
	if err != nil {
		t.Fatalf("count orders after reclamation: %v", err)
	}
	if totalCount != 2 || originalCount != 1 || newCount != 1 {
		t.Errorf("got %d orders, %d original and %d new, want 2 total with one of each",
			totalCount, originalCount, newCount)
	}
}

func TestPostgresIdempotencyRepository_Complete_StartsRetention(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const key = "completion-time"
	var beforeComplete time.Time
	err := database.NewTransactionManager(db).WithinTransaction(ctx, func(tx *sql.Tx) error {
		claims := NewPostgresIdempotencyRepository(tx)
		claim, err := claims.Claim(ctx, customerID, key, strings.Repeat("a", 64))
		if err != nil {
			return err
		}
		if !claim.Acquired {
			return errors.New("expected a new claim")
		}
		testOrder := &Order{
			CustomerID:  customerID,
			Status:      OrderStatusPending,
			TotalAmount: 2500,
			Items: []OrderItem{
				{ProductID: productIDs[0], Quantity: 1, UnitPrice: 2500},
			},
		}
		if err := NewPostgresRepository(tx).Create(ctx, testOrder); err != nil {
			return err
		}
		// Bound completion using the database clock after the order has been written.
		if err := tx.QueryRowContext(ctx, "SELECT statement_timestamp()").Scan(&beforeComplete); err != nil {
			return err
		}
		return claims.Complete(ctx, customerID, key, testOrder.ID)
	})
	if err != nil {
		t.Fatalf("create order and complete claim: %v", err)
	}

	var createdAt, expiresAt, afterComplete time.Time
	err = db.QueryRowContext(ctx, `
		SELECT created_at, expires_at, statement_timestamp()
		FROM order_idempotency
		WHERE customer_id = $1 AND idempotency_key = $2
	`, customerID, key).Scan(&createdAt, &expiresAt, &afterComplete)
	if err != nil {
		t.Fatalf("read claim timestamps: %v", err)
	}
	if createdAt.Before(beforeComplete) || createdAt.After(afterComplete) {
		t.Errorf("retention started at %v, want between %v and %v", createdAt, beforeComplete, afterComplete)
	}
	if diff := expiresAt.Sub(createdAt); diff < 24*time.Hour-time.Millisecond ||
		diff > 24*time.Hour+time.Millisecond {
		t.Errorf("expected a 24-hour retention period, got %v", diff)
	}
}

func TestPostgresIdempotencyRepository_Complete_MissingClaim(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	testOrder := &Order{
		CustomerID:  customerID,
		Status:      OrderStatusPending,
		TotalAmount: 2500,
		Items: []OrderItem{
			{ProductID: productIDs[0], Quantity: 1, UnitPrice: 2500},
		},
	}
	manager := database.NewTransactionManager(db)
	err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		if err := NewPostgresRepository(tx).Create(ctx, testOrder); err != nil {
			return fmt.Errorf("create test order: %w", err)
		}
		// Deliberately skip Claim so the key has no matching record.
		return NewPostgresIdempotencyRepository(tx).Complete(ctx, customerID, "missing-key", testOrder.ID)
	})
	if err == nil || !strings.Contains(err.Error(), "expected 1 affected row, got 0") {
		t.Fatalf("expected a zero-row completion error, got %v", err)
	}

	var exists bool
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM orders
			WHERE id = $1 AND customer_id = $2
		)
	`, testOrder.ID, customerID).Scan(&exists)
	if err != nil {
		t.Fatalf("check order after rollback: %v", err)
	}
	if exists {
		t.Errorf("order %d exists after transaction rollback", testOrder.ID)
	}
}

func TestPostgresIdempotencyRepository_Complete_OrderBelongsToAnotherCustomer(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, _ := createOrderTestFixtures(t, db)
	otherCustomerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const key = "shared-key"
	hash := strings.Repeat("a", 64)
	otherOrderID := createCompletedOrderClaim(
		t, ctx, database.NewTransactionManager(db), otherCustomerID, productIDs[0], key, hash,
	)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin claim transaction: %v", err)
	}
	defer tx.Rollback()

	repo := NewPostgresIdempotencyRepository(tx)
	claim, err := repo.Claim(ctx, customerID, key, hash)
	if err != nil {
		t.Fatalf("claim key: %v", err)
	}
	if !claim.Acquired {
		t.Fatal("expected a new claim for the other customer")
	}

	err = repo.Complete(ctx, customerID, key, otherOrderID)
	if err == nil || !strings.Contains(err.Error(), "expected 1 affected row, got 0") {
		t.Fatalf("expected a zero-row completion error, got %v", err)
	}

	// Inspect the claim before rollback so rollback cannot hide an incorrect update.
	var linkedID sql.NullInt64
	err = tx.QueryRowContext(ctx, `
		SELECT order_id FROM order_idempotency
		WHERE customer_id = $1 AND idempotency_key = $2
	`, customerID, key).Scan(&linkedID)
	if err != nil {
		t.Fatalf("read pending claim: %v", err)
	}
	if linkedID.Valid {
		t.Errorf("claim linked to order %d, want NULL", linkedID.Int64)
	}
}

func TestPostgresIdempotencyRepository_Complete_AlreadyCompleted(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const key = "order-abc"
	manager := database.NewTransactionManager(db)
	originalID := createCompletedOrderClaim(
		t, ctx, manager, customerID, productIDs[0], key, strings.Repeat("a", 64),
	)

	// Commit the second order independently so the failed completion cannot roll it back.
	secondOrder := &Order{
		CustomerID:  customerID,
		Status:      OrderStatusPending,
		TotalAmount: 2500,
		Items: []OrderItem{
			{ProductID: productIDs[1], Quantity: 1, UnitPrice: 2500},
		},
	}
	err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		return NewPostgresRepository(tx).Create(ctx, secondOrder)
	})
	if err != nil {
		t.Fatalf("create second order: %v", err)
	}
	if secondOrder.ID <= 0 || secondOrder.ID == originalID {
		t.Fatalf("expected a distinct positive order ID, got %d", secondOrder.ID)
	}

	err = manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		return NewPostgresIdempotencyRepository(tx).Complete(ctx, customerID, key, secondOrder.ID)
	})
	if err == nil || !strings.Contains(err.Error(), "expected 1 affected row, got 0") {
		t.Fatalf("expected a zero-row completion error, got %v", err)
	}

	var storedOrderID int64
	var secondExists bool
	err = db.QueryRowContext(ctx, `
		SELECT order_id, EXISTS (
			SELECT 1 FROM orders WHERE customer_id = $1 AND id = $3
		)
		FROM order_idempotency
		WHERE customer_id = $1 AND idempotency_key = $2
	`, customerID, key, secondOrder.ID).Scan(&storedOrderID, &secondExists)
	if err != nil {
		t.Fatalf("check completed claim and second order: %v", err)
	}
	if storedOrderID != originalID {
		t.Errorf("claim points to order %d, want original order %d", storedOrderID, originalID)
	}
	if !secondExists {
		t.Errorf("second order %d missing after failed completion", secondOrder.ID)
	}
}

func waitForPostgresLock(
	ctx context.Context,
	db *sql.DB,
	pid int,
) error {
	const query = `
		SELECT COALESCE(wait_event_type = 'Lock', false)
		FROM pg_stat_activity
		WHERE pid = $1
	`
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	for {
		var waiting bool
		err := db.QueryRowContext(ctx, query, pid).Scan(&waiting)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("check PostgreSQL lock wait for PID %d: %w", pid, err)
		}
		if waiting {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func TestPostgresIdempotencyRepository_Claim_ConcurrentSameKey(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	const key = "concurrent-order"
	hash := strings.Repeat("a", 64)

	manager := database.NewTransactionManager(db)

	claimAcquired := make(chan struct{})
	allowCommit := make(chan struct{})
	secondClaimStarted := make(chan struct{})
	secondPIDResult := make(chan int, 1)
	firstResult := make(chan error, 1)

	type claimResult struct {
		claim IdempotencyClaim
		err   error
	}

	secondResult := make(chan claimResult, 1)

	go func() {
		err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
			repo := NewPostgresIdempotencyRepository(tx)

			claim, err := repo.Claim(ctx, customerID, key, hash)
			if err != nil {
				return err
			}

			if !claim.Acquired || claim.OrderID != 0 {
				return fmt.Errorf("unexpected first claim: %+v", claim)
			}

			close(claimAcquired)

			// Keep the transaction open until the test allows it to commit.
			select {
			case <-allowCommit:
				testOrder := &Order{
					CustomerID:  customerID,
					Status:      OrderStatusPending,
					TotalAmount: 2500,
					Items: []OrderItem{
						{ProductID: productIDs[0], Quantity: 1, UnitPrice: 2500},
					},
				}

				if err := NewPostgresRepository(tx).Create(ctx, testOrder); err != nil {
					return fmt.Errorf("create order in transaction A: %w", err)
				}

				if err := repo.Complete(ctx, customerID, key, testOrder.ID); err != nil {
					return fmt.Errorf("complete claim in transaction A: %w", err)
				}

				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})

		firstResult <- err
	}()

	select {
	case <-claimAcquired:
	case <-ctx.Done():
		t.Fatal("transaction A did not acquire the claim in time")
	}

	go func() {
		var result claimResult

		err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
			repo := NewPostgresIdempotencyRepository(tx)

			var secondPID int
			if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&secondPID); err != nil {
				return fmt.Errorf("get second transaction backend PID: %w", err)
			}
			secondPIDResult <- secondPID
			close(secondClaimStarted)

			claim, err := repo.Claim(ctx, customerID, key, hash)
			if err != nil {
				return err
			}

			result.claim = claim
			return nil
		})

		result.err = err
		secondResult <- result
	}()

	var secondPID int
	select {
	case secondPID = <-secondPIDResult:
	case <-ctx.Done():
		t.Fatal("transaction B did not report its backend PID")
	}

	select {
	case <-secondClaimStarted:
	case <-ctx.Done():
		t.Fatal("transaction B did not start its claim")
	}

	if err := waitForPostgresLock(ctx, db, secondPID); err != nil {
		t.Fatalf("transaction B did not enter a PostgreSQL lock wait: %v", err)
	}
	close(allowCommit)

	select {
	case err := <-firstResult:
		if err != nil {
			t.Fatalf("transaction A failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for transaction A")
	}

	var result claimResult
	select {
	case result = <-secondResult:
	case <-ctx.Done():
		t.Fatal("timed out waiting for transaction B")
	}
	if result.err != nil {
		t.Fatalf("transaction B failed: %v", result.err)
	}
	if result.claim.Acquired {
		t.Error("transaction B acquired the key; expected an existing claim")
	}
	if result.claim.OrderID <= 0 {
		t.Errorf("transaction B returned invalid order ID %d", result.claim.OrderID)
	}

	var orderCount, claimCount int
	var linkedOrderID int64
	err := db.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM orders WHERE customer_id = $1),
		       (SELECT COUNT(*) FROM order_idempotency WHERE customer_id = $1),
		       o.id
		FROM order_idempotency AS i
		JOIN orders AS o ON o.id = i.order_id AND o.customer_id = i.customer_id
		WHERE i.customer_id = $1 AND i.idempotency_key = $2
	`, customerID, key).Scan(&orderCount, &claimCount, &linkedOrderID)
	if err != nil {
		t.Fatalf("read order and claim after concurrent requests: %v", err)
	}
	if orderCount != 1 || claimCount != 1 {
		t.Errorf("got %d orders and %d claims, want one of each", orderCount, claimCount)
	}
	if linkedOrderID != result.claim.OrderID {
		t.Errorf("claim references order %d, transaction B returned %d", linkedOrderID, result.claim.OrderID)
	}
}

func TestPostgresIdempotencyRepository_Claim_ConcurrentFirstTransactionRollback(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	const key = "concurrent-rollback"
	hash := strings.Repeat("a", 64)
	manager := database.NewTransactionManager(db)

	claimAcquired := make(chan struct{})
	allowRollback := make(chan struct{})
	secondPIDResult := make(chan int, 1)
	firstResult := make(chan error, 1)
	errRollback := errors.New("simulate first request failure")

	type claimResult struct {
		claim   IdempotencyClaim
		orderID int64
		err     error
	}
	secondResult := make(chan claimResult, 1)

	// Transaction A.
	go func() {
		err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
			repo := NewPostgresIdempotencyRepository(tx)
			claim, err := repo.Claim(ctx, customerID, key, hash)
			if err != nil {
				return err
			}
			if !claim.Acquired || claim.OrderID != 0 {
				return fmt.Errorf("unexpected first claim: %+v", claim)
			}

			close(claimAcquired)
			select {
			case <-allowRollback:
				return errRollback
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		firstResult <- err
	}()

	select {
	case <-claimAcquired:
	case <-ctx.Done():
		t.Fatal("transaction A did not acquire the claim in time")
	}

	// Transaction B.
	go func() {
		var result claimResult
		result.err = manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
			repo := NewPostgresIdempotencyRepository(tx)

			var secondPID int
			if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&secondPID); err != nil {
				return fmt.Errorf("get second transaction backend PID: %w", err)
			}
			secondPIDResult <- secondPID

			claim, err := repo.Claim(ctx, customerID, key, hash)
			if err != nil {
				return err
			}
			result.claim = claim
			if !claim.Acquired || claim.OrderID != 0 {
				return fmt.Errorf("unexpected second claim: %+v", claim)
			}

			testOrder := &Order{
				CustomerID:  customerID,
				Status:      OrderStatusPending,
				TotalAmount: 2500,
				Items: []OrderItem{
					{ProductID: productIDs[0], Quantity: 1, UnitPrice: 2500},
				},
			}
			if err := NewPostgresRepository(tx).Create(ctx, testOrder); err != nil {
				return fmt.Errorf("create order in transaction B: %w", err)
			}
			if err := repo.Complete(ctx, customerID, key, testOrder.ID); err != nil {
				return fmt.Errorf("complete claim in transaction B: %w", err)
			}
			result.orderID = testOrder.ID
			return nil
		})
		secondResult <- result
	}()

	var secondPID int
	select {
	case secondPID = <-secondPIDResult:
	case <-ctx.Done():
		t.Fatal("transaction B did not report its backend PID")
	}

	if err := waitForPostgresLock(ctx, db, secondPID); err != nil {
		t.Fatalf("transaction B did not enter a PostgreSQL lock wait: %v", err)
	}
	close(allowRollback)

	select {
	case err := <-firstResult:
		if !errors.Is(err, errRollback) {
			t.Fatalf("transaction A returned %v, want %v", err, errRollback)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for transaction A")
	}

	var result claimResult
	select {
	case result = <-secondResult:
	case <-ctx.Done():
		t.Fatal("timed out waiting for transaction B")
	}

	if result.err != nil {
		t.Fatalf("transaction B failed: %v", result.err)
	}
	if !result.claim.Acquired {
		t.Error("transaction B did not acquire the key after transaction A rolled back")
	}
	if result.orderID <= 0 {
		t.Errorf("transaction B returned invalid order ID %d", result.orderID)
	}
	if result.claim.OrderID != 0 {
		t.Errorf("new claim unexpectedly returned order ID %d", result.claim.OrderID)
	}

	var orderCount, claimCount int
	var storedHash string
	var storedOrderID int64

	err := db.QueryRowContext(ctx, `
		SELECT
			(SELECT COUNT(*) FROM orders WHERE customer_id = $1),
			(SELECT COUNT(*) FROM order_idempotency WHERE customer_id = $1),
			request_hash,
			order_id
		FROM order_idempotency
		WHERE customer_id = $1 AND idempotency_key = $2
	`, customerID, key).Scan(
		&orderCount,
		&claimCount,
		&storedHash,
		&storedOrderID,
	)
	if err != nil {
		t.Fatalf("read final order and claim state: %v", err)
	}

	if orderCount != 1 || claimCount != 1 {
		t.Errorf("got %d orders and %d claims, want one of each",
			orderCount, claimCount)
	}
	if storedHash != hash {
		t.Errorf("got request hash %q, want %q", storedHash, hash)
	}
	if storedOrderID != result.orderID {
		t.Errorf("claim references order %d, want %d",
			storedOrderID, result.orderID)
	}
}
