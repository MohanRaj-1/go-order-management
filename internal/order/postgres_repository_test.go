package order

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/MohanRaj-1/go-order-management/internal/database"
	"github.com/jackc/pgx/v5/pgconn"
)

func openOrderTestDB(t *testing.T) *sql.DB {
	t.Helper()

	connectionString := os.Getenv("TEST_DATABASE_URL")
	if connectionString == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	db, err := database.Open(ctx, connectionString, database.DefaultConfig())
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}

	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})

	return db
}

func createOrderTestFixtures(t *testing.T, db *sql.DB) (int64, []int64) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())

	var customerID int64
	err := db.QueryRowContext(
		ctx,
		`INSERT INTO customers (name, email)
		 VALUES ($1, $2)
		 RETURNING id`,
		"Order Repository Test",
		"order-test-"+suffix+"@example.com",
	).Scan(&customerID)
	if err != nil {
		t.Fatalf("create test customer: %v", err)
	}

	productIDs := make([]int64, 0, 2)

	for i := 1; i <= 2; i++ {
		var productID int64

		err := db.QueryRowContext(
			ctx,
			`INSERT INTO products (sku, name, description, price, status)
			 VALUES ($1, $2, $3, $4, $5)
			 RETURNING id`,
			fmt.Sprintf("order-test-%s-%d", suffix, i),
			fmt.Sprintf("Order Test Product %d", i),
			"Integration test product",
			"25.00",
			"ACTIVE",
		).Scan(&productID)
		if err != nil {
			t.Fatalf("create test product: %v", err)
		}

		productIDs = append(productIDs, productID)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(), 5*time.Second,
		)
		defer cleanupCancel()

		// Remove dependent records before their referenced records.
		_, err := db.ExecContext(
			cleanupCtx,
			"DELETE FROM order_idempotency WHERE customer_id = $1",
			customerID,
		)
		if err != nil {
			t.Errorf("clean up idempotency records: %v", err)
		}

		_, err = db.ExecContext(
			cleanupCtx,
			`DELETE FROM order_items
			 WHERE order_id IN (
			     SELECT id FROM orders WHERE customer_id = $1
			 )`,
			customerID,
		)
		if err != nil {
			t.Errorf("clean up test order items: %v", err)
		}

		_, err = db.ExecContext(
			cleanupCtx,
			"DELETE FROM orders WHERE customer_id = $1",
			customerID,
		)
		if err != nil {
			t.Errorf("clean up test orders: %v", err)
		}

		_, err = db.ExecContext(
			cleanupCtx,
			"DELETE FROM products WHERE id = ANY($1)",
			productIDs,
		)
		if err != nil {
			t.Errorf("clean up test products: %v", err)
		}

		_, err = db.ExecContext(
			cleanupCtx,
			"DELETE FROM customers WHERE id = $1",
			customerID,
		)
		if err != nil {
			t.Errorf("clean up test customer: %v", err)
		}
	})

	return customerID, productIDs
}

func TestPostgresRepository_Create_Success(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	repository := NewPostgresRepository(db)

	testOrder := &Order{
		CustomerID:  customerID,
		Status:      OrderStatusPending,
		TotalAmount: 7500,
		Items: []OrderItem{
			{
				ProductID: productIDs[0],
				Quantity:  2,
				UnitPrice: 2500,
			},
			{
				ProductID: productIDs[1],
				Quantity:  1,
				UnitPrice: 2500,
			},
		},
	}

	if err := repository.Create(ctx, testOrder); err != nil {
		t.Fatalf("create order: %v", err)
	}

	if testOrder.ID <= 0 {
		t.Fatal("expected generated order ID")
	}

	if testOrder.CreatedAt.IsZero() || testOrder.UpdatedAt.IsZero() {
		t.Fatal("expected generated order timestamps")
	}

	for i, item := range testOrder.Items {
		if item.ID <= 0 {
			t.Errorf("item %d: expected generated ID", i)
		}

		if item.OrderID != testOrder.ID {
			t.Errorf(
				"item %d: expected order ID %d, got %d",
				i, testOrder.ID, item.OrderID,
			)
		}

		if item.CreatedAt.IsZero() || item.UpdatedAt.IsZero() {
			t.Errorf("item %d: expected generated timestamps", i)
		}
	}

	var persistedTotal int64
	err := db.QueryRowContext(
		ctx,
		"SELECT (total_amount * 100)::bigint FROM orders WHERE id = $1",
		testOrder.ID,
	).Scan(&persistedTotal)
	if err != nil {
		t.Fatalf("read persisted order total: %v", err)
	}

	if persistedTotal != testOrder.TotalAmount {
		t.Errorf(
			"expected total %d paise, got %d paise",
			testOrder.TotalAmount, persistedTotal,
		)
	}

	var itemCount int
	err = db.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM order_items WHERE order_id = $1",
		testOrder.ID,
	).Scan(&itemCount)
	if err != nil {
		t.Fatalf("count persisted order items: %v", err)
	}

	if itemCount != len(testOrder.Items) {
		t.Errorf(
			"expected %d items, got %d",
			len(testOrder.Items), itemCount,
		)
	}

	var persistedPrice int64
	err = db.QueryRowContext(
		ctx,
		`SELECT (unit_price * 100)::bigint
		 FROM order_items
		 WHERE order_id = $1 AND product_id = $2`,
		testOrder.ID,
		productIDs[0],
	).Scan(&persistedPrice)
	if err != nil {
		t.Fatalf("read persisted item price: %v", err)
	}

	if persistedPrice != 2500 {
		t.Errorf("expected unit price 2500 paise, got %d", persistedPrice)
	}
}

func TestPostgresRepository_Create_RollbackOnItemFailure(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	transactionManager := database.NewTransactionManager(db)

	testOrder := &Order{
		CustomerID:  customerID,
		Status:      OrderStatusPending,
		TotalAmount: 7500,
		Items: []OrderItem{
			{
				ProductID: productIDs[0],
				Quantity:  2,
				UnitPrice: 2500,
			},
			{
				ProductID: -999999,
				Quantity:  1,
				UnitPrice: 2500,
			},
		},
	}

	err := transactionManager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		repository := NewPostgresRepository(tx)
		return repository.Create(ctx, testOrder)
	})

	if err == nil {
		t.Fatal("expected item insertion to fail")
	}

	var orderCount int
	err = db.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM orders WHERE customer_id = $1",
		customerID,
	).Scan(&orderCount)
	if err != nil {
		t.Fatalf("count orders after rollback: %v", err)
	}

	if orderCount != 0 {
		t.Errorf("expected zero persisted orders after rollback, got %d", orderCount)
	}
}

func TestPostgresRepository_GetByID_Success(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	repository := NewPostgresRepository(db)
	want := &Order{
		CustomerID:  customerID,
		Status:      OrderStatusPending,
		TotalAmount: 7500,
		Items: []OrderItem{
			{ProductID: productIDs[0], Quantity: 2, UnitPrice: 2500},
			{ProductID: productIDs[1], Quantity: 1, UnitPrice: 2500},
		},
	}
	if err := repository.Create(ctx, want); err != nil {
		t.Fatalf("create order: %v", err)
	}

	if _, err := db.ExecContext(ctx, "UPDATE products SET price = 39.99 WHERE id = ANY($1)", productIDs); err != nil {
		t.Fatalf("change product prices after order creation: %v", err)
	}

	got, err := repository.GetByID(ctx, want.ID)
	if err != nil {
		t.Fatalf("get order by ID: %v", err)
	}
	if got == nil {
		t.Fatal("expected an order")
	}
	if got.ID != want.ID || got.CustomerID != customerID || got.Status != want.Status {
		t.Errorf("got ID %d, customer ID %d, status %s; want ID %d, customer ID %d, status %s",
			got.ID, got.CustomerID, got.Status, want.ID, customerID, want.Status)
	}
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() ||
		!got.CreatedAt.Equal(want.CreatedAt) || !got.UpdatedAt.Equal(want.UpdatedAt) {
		t.Errorf("got created_at %v and updated_at %v; want %v and %v",
			got.CreatedAt, got.UpdatedAt, want.CreatedAt, want.UpdatedAt)
	}
	if got.TotalAmount != want.TotalAmount {
		t.Errorf("got total %d paise, want %d paise", got.TotalAmount, want.TotalAmount)
	}
	if len(got.Items) != len(want.Items) {
		t.Fatalf("got %d items, want %d", len(got.Items), len(want.Items))
	}

	for i, wantItem := range want.Items {
		gotItem := got.Items[i]
		if gotItem.ID <= 0 {
			t.Errorf("item %d: expected a generated ID, got %d", i, gotItem.ID)
		}
		if gotItem.OrderID != want.ID {
			t.Errorf("item %d: got order ID %d, want %d", i, gotItem.OrderID, want.ID)
		}
		if gotItem.CreatedAt.IsZero() || gotItem.UpdatedAt.IsZero() {
			t.Errorf("item %d: expected non-zero timestamps", i)
		}
		if gotItem.ProductID != wantItem.ProductID || gotItem.Quantity != wantItem.Quantity ||
			gotItem.UnitPrice != wantItem.UnitPrice {
			t.Errorf("item %d: got product ID %d, quantity %d, unit price %d paise; want %d, %d, %d paise",
				i, gotItem.ProductID, gotItem.Quantity, gotItem.UnitPrice,
				wantItem.ProductID, wantItem.Quantity, wantItem.UnitPrice)
		}
	}
}

func TestPostgresRepository_GetByID_NotFound(t *testing.T) {
	repository := NewPostgresRepository(openOrderTestDB(t))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const nonexistentOrderID int64 = 999999999
	_, err := repository.GetByID(ctx, nonexistentOrderID)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestPostgresRepository_GetByID_CancelledContext(t *testing.T) {
	repository := NewPostgresRepository(openOrderTestDB(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := repository.GetByID(ctx, -1)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestPostgresRepository_GetByIDForUpdate_Success(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	want := &Order{
		CustomerID:  customerID,
		Status:      OrderStatusPending,
		TotalAmount: 7500,
		Items: []OrderItem{
			{ProductID: productIDs[0], Quantity: 2, UnitPrice: 2500},
			{ProductID: productIDs[1], Quantity: 1, UnitPrice: 2500},
		},
	}
	if err := NewPostgresRepository(db).Create(ctx, want); err != nil {
		t.Fatalf("create order: %v", err)
	}

	const tryLock = "SELECT id FROM orders WHERE id = $1 FOR UPDATE NOWAIT"
	manager := database.NewTransactionManager(db)
	err := manager.WithinTransaction(ctx, func(tx *sql.Tx) error {
		got, err := NewPostgresRepository(tx).GetByIDForUpdate(ctx, want.ID)
		if err != nil {
			return fmt.Errorf("get locked order: %w", err)
		}
		if got == nil || got.ID != want.ID || got.CustomerID != want.CustomerID ||
			got.Status != want.Status || got.TotalAmount != want.TotalAmount {
			return fmt.Errorf("got order %+v, want %+v", got, want)
		}
		if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
			return fmt.Errorf("expected non-zero order timestamps")
		}
		if len(got.Items) != len(want.Items) {
			return fmt.Errorf("got %d items, want %d", len(got.Items), len(want.Items))
		}
		for i, item := range got.Items {
			expected := want.Items[i]
			if item.ID != expected.ID || item.OrderID != want.ID ||
				item.ProductID != expected.ProductID || item.Quantity != expected.Quantity ||
				item.UnitPrice != expected.UnitPrice {
				return fmt.Errorf("item %d: got %+v, want %+v", i, item, expected)
			}
		}

		// The pool must use another connection while tx holds its connection.
		var lockedID int64
		err = db.QueryRowContext(ctx, tryLock, want.ID).Scan(&lockedID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
			return fmt.Errorf("expected lock_not_available from a second connection, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var lockedID int64
	if err := db.QueryRowContext(ctx, tryLock, want.ID).Scan(&lockedID); err != nil {
		t.Fatalf("acquire order lock after commit: %v", err)
	}
}

func TestPostgresRepository_GetByIDForUpdate_NotFound(t *testing.T) {
	db := openOrderTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const nonexistentOrderID int64 = 999999999
	err := database.NewTransactionManager(db).WithinTransaction(ctx, func(tx *sql.Tx) error {
		_, err := NewPostgresRepository(tx).GetByIDForUpdate(ctx, nonexistentOrderID)
		return err
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestPostgresRepository_GetByIDForUpdate_CancelledContext(t *testing.T) {
	db := openOrderTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := database.NewTransactionManager(db).WithinTransaction(ctx, func(tx *sql.Tx) error {
		queryCtx, cancelQuery := context.WithCancel(ctx)
		cancelQuery()
		_, err := NewPostgresRepository(tx).GetByIDForUpdate(queryCtx, -1)
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestPostgresRepository_ListByCustomerID_Pagination(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	otherCustomerID, _ := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	repository := NewPostgresRepository(db)
	baseTime := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	var newestFirst [5]*Order
	// Insert in a different order from the expected timestamp sort.
	for _, position := range []int{2, 0, 4, 1, 3} {
		order := &Order{CustomerID: customerID, Status: OrderStatusPending}
		if position == 0 {
			order.Status = OrderStatusConfirmed
			order.TotalAmount = 10000
			order.Items = []OrderItem{
				{ProductID: productIDs[0], Quantity: 3, UnitPrice: 2500},
				{ProductID: productIDs[1], Quantity: 1, UnitPrice: 2500},
			}
		}
		if err := repository.Create(ctx, order); err != nil {
			t.Fatalf("create order at position %d: %v", position, err)
		}
		order.CreatedAt = baseTime.Add(-time.Duration(position) * time.Hour)
		if _, err := db.ExecContext(ctx, "UPDATE orders SET created_at = $1 WHERE id = $2", order.CreatedAt, order.ID); err != nil {
			t.Fatalf("set creation time for order %d: %v", order.ID, err)
		}
		newestFirst[position] = order
	}
	if err := repository.Create(ctx, &Order{CustomerID: otherCustomerID, Status: OrderStatusPending}); err != nil {
		t.Fatalf("create order for other customer: %v", err)
	}

	tests := []struct {
		name   string
		limit  int
		offset int
		want   []*Order
	}{
		{name: "first page", limit: 2, want: newestFirst[:2]},
		{name: "second page", limit: 2, offset: 2, want: newestFirst[2:4]},
		{name: "last page", limit: 2, offset: 4, want: newestFirst[4:]},
		{name: "past last page", limit: 2, offset: 5, want: newestFirst[5:]},
		{name: "all orders", limit: 10, want: newestFirst[:]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, total, err := repository.ListByCustomerID(ctx, customerID, tt.limit, tt.offset)
			if err != nil {
				t.Fatalf("list orders: %v", err)
			}
			if total != 5 {
				t.Errorf("got total %d, want 5", total)
			}
			if got == nil || len(got) != len(tt.want) {
				t.Fatalf("got summaries %v, want a non-nil slice of length %d", got, len(tt.want))
			}
			for i, order := range tt.want {
				want := OrderSummary{
					ID:          order.ID,
					CustomerID:  order.CustomerID,
					Status:      order.Status,
					TotalAmount: order.TotalAmount,
					ItemCount:   len(order.Items),
					CreatedAt:   order.CreatedAt.UTC(),
					UpdatedAt:   order.UpdatedAt.UTC(),
				}
				summary := got[i]
				summary.CreatedAt = summary.CreatedAt.UTC()
				summary.UpdatedAt = summary.UpdatedAt.UTC()
				if summary != want {
					t.Errorf("summary %d: got %+v, want %+v", i, summary, want)
				}
			}
		})
	}
}

func TestPostgresRepository_ListByCustomerID_EmptyCustomer(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, _ := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	summaries, total, err := NewPostgresRepository(db).ListByCustomerID(ctx, customerID, 2, 0)
	if err != nil {
		t.Fatalf("list orders: %v", err)
	}
	if summaries == nil || len(summaries) != 0 || total != 0 {
		t.Fatalf("got summaries %#v and total %d, want a non-nil empty slice and total 0", summaries, total)
	}
}

func TestPostgresRepository_ListByCustomerID_CancelledContext(t *testing.T) {
	repository := NewPostgresRepository(openOrderTestDB(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, err := repository.ListByCustomerID(ctx, -1, 2, 0)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestPostgresRepository_UpdateStatus_Success(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	repository := NewPostgresRepository(db)
	order := &Order{
		CustomerID:  customerID,
		Status:      OrderStatusPending,
		TotalAmount: 2500,
		Items:       []OrderItem{{ProductID: productIDs[0], Quantity: 1, UnitPrice: 2500}},
	}
	if err := repository.Create(ctx, order); err != nil {
		t.Fatalf("create order: %v", err)
	}

	oldUpdatedAt := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, "UPDATE orders SET updated_at = $1 WHERE id = $2", oldUpdatedAt, order.ID); err != nil {
		t.Fatalf("set old order timestamp: %v", err)
	}
	if err := repository.UpdateStatus(ctx, order.ID, OrderStatusConfirmed); err != nil {
		t.Fatalf("update order status: %v", err)
	}

	got, err := repository.GetByID(ctx, order.ID)
	if err != nil {
		t.Fatalf("get updated order: %v", err)
	}
	if got.Status != OrderStatusConfirmed {
		t.Errorf("got status %s, want %s", got.Status, OrderStatusConfirmed)
	}
	if !got.UpdatedAt.After(oldUpdatedAt) {
		t.Errorf("got updated_at %v, want a timestamp later than %v", got.UpdatedAt, oldUpdatedAt)
	}
}

func TestPostgresRepository_UpdateStatus_NotFound(t *testing.T) {
	repository := NewPostgresRepository(openOrderTestDB(t))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const nonexistentOrderID int64 = 999999999
	err := repository.UpdateStatus(ctx, nonexistentOrderID, OrderStatusConfirmed)
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("expected wrapped sql.ErrNoRows, got %v", err)
	}
}

func TestPostgresRepository_UpdateStatus_CancelledContext(t *testing.T) {
	repository := NewPostgresRepository(openOrderTestDB(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := repository.UpdateStatus(ctx, -1, OrderStatusConfirmed)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
