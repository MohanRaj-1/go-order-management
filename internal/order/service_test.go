package order

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/MohanRaj-1/go-order-management/internal/customer"
	"github.com/MohanRaj-1/go-order-management/internal/database"
	"github.com/MohanRaj-1/go-order-management/internal/inventory"
	"github.com/MohanRaj-1/go-order-management/internal/product"
	"github.com/jackc/pgx/v5/pgconn"
)

func testIdempotencyKey(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("test-%s", t.Name())
}

func requireNewOrder(t *testing.T, result *CreateOrderResult) *Order {
	t.Helper()
	if result == nil || result.Order == nil {
		t.Fatal("expected a created order")
	}
	if result.Replayed {
		t.Fatal("expected a newly created order, got a replay")
	}
	return result.Order
}

func TestSortItemsByProductID(t *testing.T) {
	itemA := OrderItem{
		ID: 2, OrderID: 7, ProductID: 10, Quantity: 1, UnitPrice: 125,
		CreatedAt: time.Unix(10, 0), UpdatedAt: time.Unix(20, 0),
	}
	itemB := OrderItem{ID: 3, OrderID: 7, ProductID: 20, Quantity: 3, UnitPrice: 250}
	itemC := OrderItem{ID: 1, OrderID: 7, ProductID: 30, Quantity: 2, UnitPrice: 375}
	tests := []struct {
		name  string
		items []OrderItem
		want  []OrderItem
	}{
		{name: "unsorted", items: []OrderItem{itemC, itemA, itemB}, want: []OrderItem{itemA, itemB, itemC}},
		{name: "already sorted", items: []OrderItem{itemA, itemB, itemC}, want: []OrderItem{itemA, itemB, itemC}},
		{name: "single item", items: []OrderItem{itemA}, want: []OrderItem{itemA}},
		{name: "empty", items: []OrderItem{}, want: []OrderItem{}},
		{name: "nil"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			original := slices.Clone(tt.items)
			got := sortItemsByProductID(tt.items)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("sorted items = %+v, want %+v", got, tt.want)
			}
			if len(got) > 0 {
				got[0] = OrderItem{}
			}
			if !reflect.DeepEqual(tt.items, original) {
				t.Errorf("input changed to %+v, want %+v", tt.items, original)
			}
		})
	}
}

func TestService_CreateOrder_Success(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cleanupOrderTestInventory(t, db, productIDs)

	wantItems := []OrderItem{
		{ProductID: productIDs[0], Quantity: 2, UnitPrice: 10000},
		{ProductID: productIDs[1], Quantity: 3, UnitPrice: 20000},
	}
	const wantTotal int64 = 80000
	const physicalQuantity int32 = 10
	inputs := make([]OrderItemInput, 0, len(wantItems))
	for _, item := range wantItems {
		if _, err := db.ExecContext(ctx, "UPDATE products SET price = $2::numeric / 100 WHERE id = $1", item.ProductID, item.UnitPrice); err != nil {
			t.Fatalf("set price for product %d: %v", item.ProductID, err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)", item.ProductID, physicalQuantity); err != nil {
			t.Fatalf("stock product %d: %v", item.ProductID, err)
		}
		inputs = append(inputs, OrderItemInput{ProductID: item.ProductID, Quantity: item.Quantity})
	}

	transactionManager := database.NewTransactionManager(db)
	service := NewService(db, transactionManager)
	result, err := service.CreateOrder(ctx, customerID, inputs, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	created := requireNewOrder(t, result)
	if created.ID <= 0 {
		t.Fatalf("expected a created order with a generated ID, got %+v", created)
	}

	checkOrder := func(t *testing.T, got *Order) {
		t.Helper()
		if got.CustomerID != customerID || got.Status != OrderStatusPending || got.TotalAmount != wantTotal {
			t.Errorf("got customer %d, status %s, total %d paise; want customer %d, status %s, total %d paise",
				got.CustomerID, got.Status, got.TotalAmount, customerID, OrderStatusPending, wantTotal)
		}
		if len(got.Items) != len(wantItems) {
			t.Fatalf("got %d items, want %d", len(got.Items), len(wantItems))
		}
		for i, want := range wantItems {
			item := got.Items[i]
			if item.ProductID != want.ProductID || item.Quantity != want.Quantity || item.UnitPrice != want.UnitPrice {
				t.Errorf("item %d: got product %d, quantity %d, price %d paise; want product %d, quantity %d, price %d paise",
					i, item.ProductID, item.Quantity, item.UnitPrice, want.ProductID, want.Quantity, want.UnitPrice)
			}
		}
	}

	t.Run("returned order", func(t *testing.T) {
		checkOrder(t, created)
	})
	t.Run("persisted order", func(t *testing.T) {
		persisted, err := NewPostgresRepository(db).GetByID(ctx, created.ID)
		if err != nil {
			t.Fatalf("read persisted order: %v", err)
		}
		checkOrder(t, persisted)
	})
	t.Run("inventory reservations", func(t *testing.T) {
		repository := inventory.NewPostgresRepository(db)
		for _, item := range wantItems {
			stock, err := repository.GetByProductID(ctx, item.ProductID)
			if err != nil {
				t.Fatalf("read inventory for product %d: %v", item.ProductID, err)
			}
			if stock.ReservedQuantity != item.Quantity {
				t.Errorf("product %d: reserved %d, want %d", item.ProductID, stock.ReservedQuantity, item.Quantity)
			}
			if stock.PhysicalQuantity != physicalQuantity {
				t.Errorf("product %d: physical quantity %d, want %d", item.ProductID, stock.PhysicalQuantity, physicalQuantity)
			}
			wantAvailable := physicalQuantity - item.Quantity
			if got := stock.AvailableQuantity(); got != wantAvailable {
				t.Errorf("product %d: available quantity %d, want %d", item.ProductID, got, wantAvailable)
			}
		}
	})
}

func TestService_CreateOrder_IdempotentReplay(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, quantity int32 = 10, 2
	if _, err := db.ExecContext(ctx,
		"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
		productID, physicalQuantity,
	); err != nil {
		t.Fatalf("stock product %d: %v", productID, err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	key := testIdempotencyKey(t)
	items := []OrderItemInput{{ProductID: productID, Quantity: quantity}}

	first, err := service.CreateOrder(ctx, customerID, items, key)
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	created := requireNewOrder(t, first)
	if created.ID <= 0 {
		t.Fatalf("expected a positive order ID, got %d", created.ID)
	}

	second, err := service.CreateOrder(ctx, customerID, items, key)
	if err != nil {
		t.Fatalf("replay order: %v", err)
	}
	if second == nil || second.Order == nil {
		t.Fatal("expected an order on replay")
	}
	if !second.Replayed {
		t.Error("expected the second request to replay the original order")
	}
	if second.Order.ID != created.ID {
		t.Errorf("replayed order ID = %d, want %d", second.Order.ID, created.ID)
	}

	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, quantity)
	assertSingleOrderAndClaim(t, ctx, db, customerID, key, created.ID)
}

func assertSingleOrderAndClaim(t *testing.T, ctx context.Context, db *sql.DB, customerID int64, key string, orderID int64) {
	t.Helper()
	var orderCount, claimCount, linkedCount int
	err := db.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM orders WHERE customer_id = $1),
		       COUNT(*),
		       COUNT(*) FILTER (WHERE order_id = $3)
		FROM order_idempotency
		WHERE customer_id = $1 AND idempotency_key = $2
	`, customerID, key, orderID).Scan(&orderCount, &claimCount, &linkedCount)
	if err != nil {
		t.Fatalf("read order and claim: %v", err)
	}
	if orderCount != 1 || claimCount != 1 {
		t.Errorf("got %d orders and %d matching claims, want one of each", orderCount, claimCount)
	}
	if linkedCount != 1 {
		t.Errorf("got %d matching claims linked to order %d, want 1", linkedCount, orderID)
	}
}

func TestService_CreateOrder_IdempotentReplayReturnsCurrentOrderState(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, quantity int32 = 10, 2
	if _, err := db.ExecContext(ctx,
		"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
		productID, physicalQuantity,
	); err != nil {
		t.Fatalf("stock product %d: %v", productID, err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	key := testIdempotencyKey(t)
	items := []OrderItemInput{{ProductID: productID, Quantity: quantity}}

	first, err := service.CreateOrder(ctx, customerID, items, key)
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	created := requireNewOrder(t, first)
	if created.Status != OrderStatusPending {
		t.Fatalf("initial order status = %s, want %s", created.Status, OrderStatusPending)
	}

	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusConfirmed); err != nil {
		t.Fatalf("confirm pending order: %v", err)
	}

	replay, err := service.CreateOrder(ctx, customerID, items, key)
	if err != nil {
		t.Fatalf("replay confirmed order: %v", err)
	}
	if replay == nil || replay.Order == nil {
		t.Fatal("expected an order on replay")
	}
	if !replay.Replayed {
		t.Error("expected an idempotent replay")
	}
	if replay.Order.ID != created.ID {
		t.Errorf("replayed order ID = %d, want %d", replay.Order.ID, created.ID)
	}
	if replay.Order.Status != OrderStatusConfirmed {
		t.Errorf("replayed order status = %s, want %s",
			replay.Order.Status, OrderStatusConfirmed)
	}

	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, quantity)
	assertSingleOrderAndClaim(t, ctx, db, customerID, key, created.ID)
}

func TestService_CreateOrder_IdempotencyKeyConflict(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, quantity int32 = 10, 2
	if _, err := db.ExecContext(ctx,
		"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
		productID, physicalQuantity,
	); err != nil {
		t.Fatalf("stock product %d: %v", productID, err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	key := testIdempotencyKey(t)
	first, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: quantity},
	}, key)
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	created := requireNewOrder(t, first)

	_, err = service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: 3},
	}, key)
	if !errors.Is(err, ErrIdempotencyKeyConflict) {
		t.Fatalf("expected ErrIdempotencyKeyConflict, got %v", err)
	}

	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, quantity)
	assertSingleOrderAndClaim(t, ctx, db, customerID, key, created.ID)
}

func TestService_CreateOrder_IdempotencyClaimRolledBackOnFailure(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, quantity int32 = 1, 2
	if _, err := db.ExecContext(ctx,
		"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
		productID, physicalQuantity,
	); err != nil {
		t.Fatalf("stock product %d: %v", productID, err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	key := testIdempotencyKey(t)
	items := []OrderItemInput{{ProductID: productID, Quantity: quantity}}

	_, err := service.CreateOrder(ctx, customerID, items, key)
	if !errors.Is(err, inventory.ErrInsufficientStock) {
		t.Fatalf("create order: got %v, want %v", err, inventory.ErrInsufficientStock)
	}

	assertNoCustomerOrders(t, ctx, db, customerID)

	var claimCount int
	err = db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM order_idempotency
		WHERE customer_id = $1 AND idempotency_key = $2
	`, customerID, key).Scan(&claimCount)
	if err != nil {
		t.Fatalf("count idempotency claims: %v", err)
	}
	if claimCount != 0 {
		t.Errorf("got %d idempotency claims, want 0", claimCount)
	}

	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, 0)

	if _, err := db.ExecContext(ctx, `
		UPDATE inventory
		SET physical_quantity = 10
		WHERE product_id = $1
	`, productID); err != nil {
		t.Fatalf("increase stock for product %d: %v", productID, err)
	}

	retry, err := service.CreateOrder(ctx, customerID, items, key)
	if err != nil {
		t.Fatalf("retry order creation: %v", err)
	}
	created := requireNewOrder(t, retry)
	if created.ID <= 0 {
		t.Fatalf("expected a positive order ID, got %d", created.ID)
	}

	assertOrderValidationStock(t, ctx, db, productID, 10, quantity)
	assertSingleOrderAndClaim(t, ctx, db, customerID, key, created.ID)
}

func TestService_CreateOrder_InsufficientInventory(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cleanupOrderTestInventory(t, db, productIDs)

	if _, err := db.ExecContext(ctx, "UPDATE products SET price = 100.00 WHERE id = ANY($1)", productIDs); err != nil {
		t.Fatalf("set test product prices: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO inventory (product_id, physical_quantity, reserved_quantity)
		VALUES ($1, 10, 0), ($2, 2, 0)`, productIDs[0], productIDs[1]); err != nil {
		t.Fatalf("stock test products: %v", err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	// Reserve the product with sufficient stock first so the second failure exercises rollback.
	_, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productIDs[0], Quantity: 3},
		{ProductID: productIDs[1], Quantity: 5},
	}, testIdempotencyKey(t))
	if !errors.Is(err, inventory.ErrInsufficientStock) {
		t.Fatalf("create order: got %v, want %v", err, inventory.ErrInsufficientStock)
	}

	repository := inventory.NewPostgresRepository(db)
	for _, productID := range productIDs {
		stock, err := repository.GetByProductID(ctx, productID)
		if err != nil {
			t.Fatalf("read inventory for product %d: %v", productID, err)
		}
		if stock.ReservedQuantity != 0 {
			t.Errorf("product %d: reserved %d after rollback, want 0", productID, stock.ReservedQuantity)
		}
	}

	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM orders WHERE customer_id = $1", customerID).Scan(&count); err != nil {
		t.Fatalf("count orders for customer %d: %v", customerID, err)
	}
	if count != 0 {
		t.Errorf("customer %d: found %d orders after rollback, want 0", customerID, count)
	}
}

func TestService_CreateOrder_OrderPersistenceFailure(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cleanupOrderTestInventory(t, db, productIDs)

	if _, err := db.ExecContext(ctx, "UPDATE products SET price = 100.00 WHERE id = ANY($1)", productIDs); err != nil {
		t.Fatalf("set test product prices: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO inventory (product_id, physical_quantity, reserved_quantity)
		VALUES ($1, 10, 0), ($2, 10, 0)`, productIDs[0], productIDs[1]); err != nil {
		t.Fatalf("stock test products: %v", err)
	}

	// Install the function and trigger atomically so a setup failure leaves neither behind.
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin trigger setup: %v", err)
	}
	defer tx.Rollback()

	const failureCode = "P9001"
	if _, err := tx.ExecContext(ctx, `
		CREATE FUNCTION test_fail_order_item_insert()
		RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'simulated order item insertion failure' USING ERRCODE = '`+failureCode+`';
		END;
		$$`); err != nil {
		t.Fatalf("create test trigger function: %v", err)
	}
	// Limit the trigger to the fixture products so other orders can still be inserted.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
		CREATE TRIGGER test_fail_order_item_insert_trigger
		BEFORE INSERT ON order_items
		FOR EACH ROW WHEN (NEW.product_id IN (%d, %d))
		EXECUTE FUNCTION test_fail_order_item_insert()`, productIDs[0], productIDs[1])); err != nil {
		t.Fatalf("create test trigger: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit trigger setup: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()

		if _, err := db.ExecContext(cleanupCtx, "DROP TRIGGER IF EXISTS test_fail_order_item_insert_trigger ON order_items"); err != nil {
			t.Errorf("drop test trigger: %v", err)
		}
		if _, err := db.ExecContext(cleanupCtx, "DROP FUNCTION IF EXISTS test_fail_order_item_insert()"); err != nil {
			t.Errorf("drop test trigger function: %v", err)
		}
	})

	service := NewService(db, database.NewTransactionManager(db))
	_, err = service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productIDs[0], Quantity: 2},
		{ProductID: productIDs[1], Quantity: 3},
	}, testIdempotencyKey(t))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != failureCode {
		t.Fatalf("create order: got %v, want the test trigger error with SQLSTATE %s", err, failureCode)
	}

	repository := inventory.NewPostgresRepository(db)
	for _, productID := range productIDs {
		stock, err := repository.GetByProductID(ctx, productID)
		if err != nil {
			t.Fatalf("read inventory for product %d: %v", productID, err)
		}
		if stock.ReservedQuantity != 0 {
			t.Errorf("product %d: reserved %d after rollback, want 0", productID, stock.ReservedQuantity)
		}
	}

	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM orders WHERE customer_id = $1", customerID).Scan(&count); err != nil {
		t.Fatalf("count orders for customer %d: %v", customerID, err)
	}
	if count != 0 {
		t.Errorf("customer %d: found %d orders after rollback, want 0", customerID, count)
	}
}

func TestService_CreateOrder_ProductNotFound(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cleanupOrderTestInventory(t, db, productIDs)

	existingProductID := productIDs[0]
	const physicalQuantity, reservedQuantity = 10, 1
	if _, err := db.ExecContext(ctx, `
		INSERT INTO inventory (product_id, physical_quantity, reserved_quantity)
		VALUES ($1, $2, $3)`, existingProductID, physicalQuantity, reservedQuantity); err != nil {
		t.Fatalf("stock test product: %v", err)
	}

	// Keep this test non-parallel because it holds a database row lock.
	// A reservation UPDATE would block on this lock even if it eventually rolled back.
	lockTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin inventory lock transaction: %v", err)
	}
	defer lockTx.Rollback()
	var lockedProductID int64
	if err := lockTx.QueryRowContext(ctx,
		"SELECT product_id FROM inventory WHERE product_id = $1 FOR UPDATE", existingProductID,
	).Scan(&lockedProductID); err != nil {
		t.Fatalf("lock inventory for product %d: %v", existingProductID, err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	_, err = service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: existingProductID, Quantity: 2},
		{ProductID: math.MaxInt64, Quantity: 1},
	}, testIdempotencyKey(t))
	if !errors.Is(err, product.ErrNotFound) {
		t.Fatalf("create order: got %v, want %v", err, product.ErrNotFound)
	}
	if err := lockTx.Rollback(); err != nil {
		t.Fatalf("release inventory lock: %v", err)
	}

	assertOrderValidationStock(t, ctx, db, existingProductID, physicalQuantity, reservedQuantity)
	assertNoCustomerOrders(t, ctx, db, customerID)
}

func TestService_CreateOrder_InactiveProduct(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cleanupOrderTestInventory(t, db, productIDs)

	if _, err := db.ExecContext(ctx, "UPDATE products SET status = $2 WHERE id = $1", productIDs[1], product.ProductStatusInactive); err != nil {
		t.Fatalf("deactivate product %d: %v", productIDs[1], err)
	}
	const physicalQuantity = 10
	if _, err := db.ExecContext(ctx, `
		INSERT INTO inventory (product_id, physical_quantity, reserved_quantity)
		VALUES ($1, $3, 0), ($2, $3, 0)`, productIDs[0], productIDs[1], physicalQuantity); err != nil {
		t.Fatalf("stock test products: %v", err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	_, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productIDs[0], Quantity: 2},
		{ProductID: productIDs[1], Quantity: 3},
	}, testIdempotencyKey(t))
	if !errors.Is(err, ErrInactiveProduct) {
		t.Fatalf("create order: got %v, want %v", err, ErrInactiveProduct)
	}

	for _, productID := range productIDs {
		assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, 0)
	}
	assertNoCustomerOrders(t, ctx, db, customerID)
}

func TestService_CreateOrder_DuplicateProducts(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cleanupOrderTestInventory(t, db, productIDs)

	productA, productB := productIDs[0], productIDs[1]
	wantItems := []OrderItem{
		{ProductID: productA, Quantity: 5, UnitPrice: 10000},
		{ProductID: productB, Quantity: 1, UnitPrice: 22500},
	}
	const wantTotal int64 = 72500
	const physicalQuantity int32 = 10
	for _, item := range wantItems {
		if _, err := db.ExecContext(ctx, "UPDATE products SET price = $2::numeric / 100 WHERE id = $1", item.ProductID, item.UnitPrice); err != nil {
			t.Fatalf("set price for product %d: %v", item.ProductID, err)
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)", item.ProductID, physicalQuantity); err != nil {
			t.Fatalf("stock product %d: %v", item.ProductID, err)
		}
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productA, Quantity: 2},
		{ProductID: productB, Quantity: 1},
		{ProductID: productA, Quantity: 3},
	}, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	created := requireNewOrder(t, result)
	if created.ID <= 0 {
		t.Fatalf("expected a created order with a generated ID, got %+v", created)
	}

	checkOrder := func(t *testing.T, got *Order) {
		t.Helper()
		if got.TotalAmount != wantTotal {
			t.Errorf("total amount %d paise, want %d", got.TotalAmount, wantTotal)
		}
		if len(got.Items) != len(wantItems) {
			t.Fatalf("got %d items, want %d", len(got.Items), len(wantItems))
		}
		itemsByProduct := make(map[int64]OrderItem, len(got.Items))
		for _, item := range got.Items {
			itemsByProduct[item.ProductID] = item
		}
		for _, want := range wantItems {
			item, ok := itemsByProduct[want.ProductID]
			if !ok {
				t.Errorf("missing order item for product %d", want.ProductID)
				continue
			}
			if item.Quantity != want.Quantity || item.UnitPrice != want.UnitPrice {
				t.Errorf("product %d: quantity %d and unit price %d paise, want %d and %d",
					want.ProductID, item.Quantity, item.UnitPrice, want.Quantity, want.UnitPrice)
			}
		}
	}

	t.Run("returned order", func(t *testing.T) {
		checkOrder(t, created)
	})
	t.Run("persisted order", func(t *testing.T) {
		persisted, err := NewPostgresRepository(db).GetByID(ctx, created.ID)
		if err != nil {
			t.Fatalf("read persisted order: %v", err)
		}
		checkOrder(t, persisted)
	})
	t.Run("inventory reservations", func(t *testing.T) {
		repository := inventory.NewPostgresRepository(db)
		for _, item := range wantItems {
			stock, err := repository.GetByProductID(ctx, item.ProductID)
			if err != nil {
				t.Fatalf("read inventory for product %d: %v", item.ProductID, err)
			}
			if stock.ReservedQuantity != item.Quantity {
				t.Errorf("product %d: reserved %d, want %d", item.ProductID, stock.ReservedQuantity, item.Quantity)
			}
			wantAvailable := physicalQuantity - item.Quantity
			if got := stock.AvailableQuantity(); got != wantAvailable {
				t.Errorf("product %d: available %d, want %d", item.ProductID, got, wantAvailable)
			}
		}
	})
}

func TestService_CreateOrder_InvalidCustomerID(t *testing.T) {
	db := openOrderTestDB(t)
	validCustomerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, reservedQuantity = 10, 1
	if _, err := db.ExecContext(ctx, `
		INSERT INTO inventory (product_id, physical_quantity, reserved_quantity)
		VALUES ($1, $2, $3)`, productID, physicalQuantity, reservedQuantity); err != nil {
		t.Fatalf("stock test product: %v", err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	for _, customerID := range []int64{0, -1} {
		t.Run(fmt.Sprintf("customer ID %d", customerID), func(t *testing.T) {
			_, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
				{ProductID: productID, Quantity: 2},
			}, testIdempotencyKey(t))
			if !errors.Is(err, ErrInvalidCustomerID) {
				t.Fatalf("create order: got %v, want %v", err, ErrInvalidCustomerID)
			}

			assertNoCustomerOrders(t, ctx, db, customerID)
			assertNoCustomerOrders(t, ctx, db, validCustomerID)
			assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, reservedQuantity)
		})
	}
}

func TestService_CreateOrder_CustomerNotFound(t *testing.T) {
	db := openOrderTestDB(t)
	validCustomerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, reservedQuantity = 10, 1
	if _, err := db.ExecContext(ctx, `
		INSERT INTO inventory (product_id, physical_quantity, reserved_quantity)
		VALUES ($1, $2, $3)`, productID, physicalQuantity, reservedQuantity); err != nil {
		t.Fatalf("stock test product: %v", err)
	}

	const missingCustomerID int64 = math.MaxInt64
	service := NewService(db, database.NewTransactionManager(db))
	_, err := service.CreateOrder(ctx, missingCustomerID, []OrderItemInput{
		{ProductID: productID, Quantity: 2},
	}, testIdempotencyKey(t))
	if !errors.Is(err, customer.ErrNotFound) {
		t.Fatalf("create order: got %v, want %v", err, customer.ErrNotFound)
	}

	assertNoCustomerOrders(t, ctx, db, missingCustomerID)
	assertNoCustomerOrders(t, ctx, db, validCustomerID)
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, reservedQuantity)
}

func TestService_CreateOrder_PriceSnapshot(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const originalPrice, updatedPrice, wantTotal int64 = 250000, 280000, 500000
	const quantity int32 = 2
	const updatePrice = "UPDATE products SET price = $2::numeric / 100 WHERE id = $1"
	if _, err := db.ExecContext(ctx, updatePrice, productID, originalPrice); err != nil {
		t.Fatalf("set initial product price: %v", err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, 10)", productID); err != nil {
		t.Fatalf("stock test product: %v", err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: quantity},
	}, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	created := requireNewOrder(t, result)
	if created.ID <= 0 {
		t.Fatalf("expected a created order with a generated ID, got %+v", created)
	}

	if _, err := db.ExecContext(ctx, updatePrice, productID, updatedPrice); err != nil {
		t.Fatalf("change product price: %v", err)
	}

	persisted, err := NewPostgresRepository(db).GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read persisted order: %v", err)
	}
	if persisted.TotalAmount != wantTotal {
		t.Errorf("order total %d paise, want %d", persisted.TotalAmount, wantTotal)
	}
	if len(persisted.Items) != 1 {
		t.Fatalf("got %d persisted items, want 1", len(persisted.Items))
	}
	item := persisted.Items[0]
	if item.ProductID != productID || item.Quantity != quantity || item.UnitPrice != originalPrice {
		t.Errorf("got product %d, quantity %d, unit price %d paise; want product %d, quantity %d, unit price %d paise",
			item.ProductID, item.Quantity, item.UnitPrice, productID, quantity, originalPrice)
	}

	currentProduct, err := product.NewPostgresRepository(db).GetByID(ctx, productID)
	if err != nil {
		t.Fatalf("read current product: %v", err)
	}
	if currentProduct.Price != updatedPrice {
		t.Errorf("current product price %d paise, want %d", currentProduct.Price, updatedPrice)
	}
}

func TestService_CreateOrder_TotalAmountOverflow(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const maxPricePaise int64 = 9_999_999_999 // Maximum price for NUMERIC(10,2).
	const quantity int32 = math.MaxInt32
	if _, err := db.ExecContext(ctx, "UPDATE products SET price = $2::numeric / 100 WHERE id = $1", productID, maxPricePaise); err != nil {
		t.Fatalf("set maximum product price: %v", err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)", productID, quantity); err != nil {
		t.Fatalf("stock test product: %v", err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	// The single line must overflow before it can contribute to the order total.
	_, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: quantity},
	}, testIdempotencyKey(t))
	if !errors.Is(err, ErrTotalAmountOverflow) {
		t.Fatalf("create order: got %v, want %v", err, ErrTotalAmountOverflow)
	}

	assertNoCustomerOrders(t, ctx, db, customerID)
	assertOrderValidationStock(t, ctx, db, productID, quantity, 0)
}

func TestService_CreateOrder_OrderTotalOverflow(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const maxPricePaise int64 = 9_999_999_999 // Maximum price for NUMERIC(10,2).
	const quantity int32 = 500_000_000
	const lineTotal int64 = maxPricePaise * int64(quantity)
	if lineTotal <= math.MaxInt64/2 {
		t.Fatalf("fixture line total %d is too small to overflow when added twice", lineTotal)
	}
	if _, err := db.ExecContext(ctx, "UPDATE products SET price = $2::numeric / 100 WHERE id = ANY($1)", productIDs, maxPricePaise); err != nil {
		t.Fatalf("set maximum product prices: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO inventory (product_id, physical_quantity)
		VALUES ($1, $3), ($2, $3)`, productIDs[0], productIDs[1], quantity); err != nil {
		t.Fatalf("stock test products: %v", err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	_, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productIDs[0], Quantity: quantity},
		{ProductID: productIDs[1], Quantity: quantity},
	}, testIdempotencyKey(t))
	if !errors.Is(err, ErrTotalAmountOverflow) {
		t.Fatalf("create order: got %v, want %v", err, ErrTotalAmountOverflow)
	}

	assertNoCustomerOrders(t, ctx, db, customerID)
	for _, productID := range productIDs {
		assertOrderValidationStock(t, ctx, db, productID, quantity, 0)
	}
}

func TestService_ListCustomerOrders(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	emptyCustomerID, _ := createOrderTestFixtures(t, db)
	service := NewService(db, database.NewTransactionManager(db))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	repository := NewPostgresRepository(db)
	older := &Order{CustomerID: customerID, Status: OrderStatusPending}
	middle := &Order{CustomerID: customerID, Status: OrderStatusPending}
	newer := &Order{
		CustomerID: customerID, Status: OrderStatusConfirmed, TotalAmount: 5000,
		Items: []OrderItem{{ProductID: productIDs[0], Quantity: 2, UnitPrice: 2500}},
	}
	for _, fixture := range []*Order{older, middle, newer} {
		if err := repository.Create(ctx, fixture); err != nil {
			t.Fatalf("create order fixture: %v", err)
		}
	}
	for i, fixture := range []*Order{middle, older} {
		createdAt := newer.CreatedAt.Add(-time.Duration(i+1) * time.Hour)
		if _, err := db.ExecContext(ctx, "UPDATE orders SET created_at = $1 WHERE id = $2", createdAt, fixture.ID); err != nil {
			t.Fatalf("set creation time for order %d: %v", fixture.ID, err)
		}
	}

	tests := []struct {
		name       string
		customerID int64
		limit      int
		offset     int
		wantOrders []*Order
		wantTotal  int64
		wantErr    error
	}{
		{name: "multiple orders", customerID: customerID, limit: DefaultOrderPageSize, wantOrders: []*Order{newer, middle, older}, wantTotal: 3},
		{name: "limit and offset", customerID: customerID, limit: 1, offset: 1, wantOrders: []*Order{middle}, wantTotal: 3},
		{name: "customer without orders", customerID: emptyCustomerID, limit: DefaultOrderPageSize},
		{name: "nonexistent customer", customerID: math.MaxInt64, limit: DefaultOrderPageSize, wantErr: customer.ErrNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, total, err := service.ListCustomerOrders(ctx, tt.customerID, tt.limit, tt.offset)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("list customer orders: got error %v, want %v", err, tt.wantErr)
			}
			if total != tt.wantTotal {
				t.Errorf("total = %d, want %d", total, tt.wantTotal)
			}
			if tt.wantErr != nil {
				if got != nil {
					t.Errorf("orders = %+v, want nil on error", got)
				}
				return
			}
			if got == nil || len(got) != len(tt.wantOrders) {
				t.Fatalf("orders = %+v, want a non-nil slice of length %d", got, len(tt.wantOrders))
			}
			for i, want := range tt.wantOrders {
				summary := got[i]
				if summary.ID != want.ID || summary.CustomerID != want.CustomerID ||
					summary.Status != want.Status || summary.TotalAmount != want.TotalAmount ||
					summary.ItemCount != len(want.Items) {
					t.Errorf("summary %d = %+v, want summary for %+v", i, summary, want)
				}
			}
		})
	}
}

func TestService_ListCustomerOrders_InvalidInput(t *testing.T) {
	service := NewService(nil, nil)
	tests := []struct {
		name       string
		customerID int64
		limit      int
		wantErr    error
	}{
		{name: "invalid customer ID", customerID: 0, limit: DefaultOrderPageSize, wantErr: ErrInvalidCustomerID},
		{name: "invalid pagination", customerID: 1, limit: 0, wantErr: ErrInvalidPagination},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			orders, total, err := service.ListCustomerOrders(context.Background(), tt.customerID, tt.limit, 0)
			if orders != nil || total != 0 || !errors.Is(err, tt.wantErr) {
				t.Fatalf("got (%v, %d, %v), want (nil, 0, %v)", orders, total, err, tt.wantErr)
			}
		})
	}
}

func TestService_UpdateOrderStatus_CancelPendingOrder(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const physicalQuantity int32 = 10
	inputs := []OrderItemInput{
		{ProductID: productIDs[0], Quantity: 2},
		{ProductID: productIDs[1], Quantity: 3},
	}
	for _, item := range inputs {
		if _, err := db.ExecContext(ctx,
			"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
			item.ProductID, physicalQuantity,
		); err != nil {
			t.Fatalf("stock product %d: %v", item.ProductID, err)
		}
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, inputs, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create pending order: %v", err)
	}
	created := requireNewOrder(t, result)
	if created.Status != OrderStatusPending {
		t.Fatalf("created order status = %s, want %s", created.Status, OrderStatusPending)
	}
	for _, item := range inputs {
		assertOrderValidationStock(t, ctx, db, item.ProductID, physicalQuantity, item.Quantity)
	}

	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusCancelled); err != nil {
		t.Fatalf("cancel pending order: %v", err)
	}

	persisted, err := NewPostgresRepository(db).GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read cancelled order: %v", err)
	}
	if persisted.Status != OrderStatusCancelled {
		t.Errorf("persisted order status = %s, want %s", persisted.Status, OrderStatusCancelled)
	}
	if len(persisted.Items) != len(inputs) {
		t.Fatalf("got %d persisted items, want %d", len(persisted.Items), len(inputs))
	}
	for i, want := range inputs {
		item := persisted.Items[i]
		if item.ID != created.Items[i].ID || item.ProductID != want.ProductID ||
			item.Quantity != want.Quantity || item.UnitPrice != created.Items[i].UnitPrice {
			t.Errorf("persisted item %d = %+v, want original item %+v with product %d and quantity %d",
				i, item, created.Items[i], want.ProductID, want.Quantity)
		}
	}

	inventoryRepository := inventory.NewPostgresRepository(db)
	for _, item := range inputs {
		stock, err := inventoryRepository.GetByProductID(ctx, item.ProductID)
		if err != nil {
			t.Fatalf("read inventory for product %d: %v", item.ProductID, err)
		}
		if stock.ReservedQuantity != 0 || stock.AvailableQuantity() != physicalQuantity {
			t.Errorf("product %d after cancellation: reserved %d, available %d; want 0 reserved and %d available",
				item.ProductID, stock.ReservedQuantity, stock.AvailableQuantity(), physicalQuantity)
		}
	}
}

func TestService_UpdateOrderStatus_CancelRollbackOnInventoryReleaseFailure(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const physicalQuantity int32 = 10
	productA, productB := productIDs[0], productIDs[1]
	inputs := []OrderItemInput{
		{ProductID: productA, Quantity: 2},
		{ProductID: productB, Quantity: 3},
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO inventory (product_id, physical_quantity)
		VALUES ($1, $3), ($2, $3)`, productA, productB, physicalQuantity); err != nil {
		t.Fatalf("stock test products: %v", err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, inputs, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create pending order: %v", err)
	}
	created := requireNewOrder(t, result)
	for _, item := range inputs {
		assertOrderValidationStock(t, ctx, db, item.ProductID, physicalQuantity, item.Quantity)
	}

	orderRepository := NewPostgresRepository(db)
	before, err := orderRepository.GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read order before cancellation: %v", err)
	}
	if before.Status != OrderStatusPending {
		t.Fatalf("order status before cancellation = %s, want %s", before.Status, OrderStatusPending)
	}
	// Verify the persisted items retain their input order.
	if len(before.Items) != 2 || before.Items[0].ProductID != productA || before.Items[1].ProductID != productB {
		t.Fatalf("expected persisted items for product %d followed by product %d, got %+v", productA, productB, before.Items)
	}

	const reducedReservation int32 = 1
	if _, err := db.ExecContext(ctx, "UPDATE inventory SET reserved_quantity = $2 WHERE product_id = $1", productB, reducedReservation); err != nil {
		t.Fatalf("reduce reservation for product %d: %v", productB, err)
	}

	err = service.UpdateOrderStatus(ctx, created.ID, OrderStatusCancelled)
	if !errors.Is(err, inventory.ErrInsufficientReservedStock) {
		t.Fatalf("cancel pending order: got %v, want %v", err, inventory.ErrInsufficientReservedStock)
	}

	after, err := orderRepository.GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read order after failed cancellation: %v", err)
	}
	if after.Status != OrderStatusPending {
		t.Errorf("order status after failed cancellation = %s, want %s", after.Status, OrderStatusPending)
	}
	assertOrderValidationStock(t, ctx, db, productA, physicalQuantity, inputs[0].Quantity)
	assertOrderValidationStock(t, ctx, db, productB, physicalQuantity, reducedReservation)
}

func TestService_UpdateOrderStatus_ConfirmPendingOrder(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const physicalQuantity int32 = 10
	inputs := []OrderItemInput{
		{ProductID: productIDs[0], Quantity: 2},
		{ProductID: productIDs[1], Quantity: 3},
	}
	for _, item := range inputs {
		if _, err := db.ExecContext(ctx,
			"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
			item.ProductID, physicalQuantity,
		); err != nil {
			t.Fatalf("stock product %d: %v", item.ProductID, err)
		}
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, inputs, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create pending order: %v", err)
	}
	created := requireNewOrder(t, result)
	if created.Status != OrderStatusPending {
		t.Fatalf("created order status = %s, want %s", created.Status, OrderStatusPending)
	}
	for _, item := range inputs {
		assertOrderValidationStock(t, ctx, db, item.ProductID, physicalQuantity, item.Quantity)
	}

	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusConfirmed); err != nil {
		t.Fatalf("confirm pending order: %v", err)
	}

	persisted, err := NewPostgresRepository(db).GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read confirmed order: %v", err)
	}
	if persisted.Status != OrderStatusConfirmed {
		t.Errorf("persisted order status = %s, want %s", persisted.Status, OrderStatusConfirmed)
	}
	for _, item := range inputs {
		assertOrderValidationStock(t, ctx, db, item.ProductID, physicalQuantity, item.Quantity)
	}
}

func TestService_UpdateOrderStatus_CancelConfirmedOrder(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	const physicalQuantity int32 = 10
	inputs := []OrderItemInput{
		{ProductID: productIDs[0], Quantity: 2},
		{ProductID: productIDs[1], Quantity: 3},
	}
	for _, item := range inputs {
		if _, err := db.ExecContext(ctx,
			"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
			item.ProductID, physicalQuantity,
		); err != nil {
			t.Fatalf("stock product %d: %v", item.ProductID, err)
		}
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, inputs, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create pending order: %v", err)
	}
	created := requireNewOrder(t, result)
	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusConfirmed); err != nil {
		t.Fatalf("confirm pending order: %v", err)
	}

	orderRepository := NewPostgresRepository(db)
	confirmed, err := orderRepository.GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read confirmed order: %v", err)
	}
	if confirmed.Status != OrderStatusConfirmed {
		t.Fatalf("persisted order status = %s, want %s", confirmed.Status, OrderStatusConfirmed)
	}
	for _, item := range inputs {
		assertOrderValidationStock(t, ctx, db, item.ProductID, physicalQuantity, item.Quantity)
	}

	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusCancelled); err != nil {
		t.Fatalf("cancel confirmed order: %v", err)
	}
	cancelled, err := orderRepository.GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read cancelled order: %v", err)
	}
	if cancelled.Status != OrderStatusCancelled {
		t.Errorf("persisted order status = %s, want %s", cancelled.Status, OrderStatusCancelled)
	}

	inventoryRepository := inventory.NewPostgresRepository(db)
	for _, item := range inputs {
		stock, err := inventoryRepository.GetByProductID(ctx, item.ProductID)
		if err != nil {
			t.Fatalf("read inventory for product %d: %v", item.ProductID, err)
		}
		if available := stock.AvailableQuantity(); stock.ReservedQuantity != 0 || available != physicalQuantity {
			t.Errorf("product %d after cancellation: got %d reserved and %d available, want 0 reserved and %d available",
				item.ProductID, stock.ReservedQuantity, available, physicalQuantity)
		}
	}
}

func TestService_UpdateOrderStatus_FulfillConfirmedOrder(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, quantity int32 = 10, 2
	if _, err := db.ExecContext(ctx,
		"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
		productID, physicalQuantity,
	); err != nil {
		t.Fatalf("stock product %d: %v", productID, err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: quantity},
	}, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create pending order: %v", err)
	}
	created := requireNewOrder(t, result)
	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusConfirmed); err != nil {
		t.Fatalf("confirm pending order: %v", err)
	}
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, quantity)

	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusFulfilled); err != nil {
		t.Fatalf("fulfill confirmed order: %v", err)
	}
	persisted, err := NewPostgresRepository(db).GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read fulfilled order: %v", err)
	}
	if persisted.Status != OrderStatusFulfilled {
		t.Errorf("persisted order status = %s, want %s", persisted.Status, OrderStatusFulfilled)
	}
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, quantity)
}

func TestService_UpdateOrderStatus_CancelFulfilledOrder(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, quantity int32 = 10, 2
	if _, err := db.ExecContext(ctx,
		"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
		productID, physicalQuantity,
	); err != nil {
		t.Fatalf("stock product %d: %v", productID, err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: quantity},
	}, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create pending order: %v", err)
	}
	created := requireNewOrder(t, result)
	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusConfirmed); err != nil {
		t.Fatalf("confirm pending order: %v", err)
	}
	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusFulfilled); err != nil {
		t.Fatalf("fulfill confirmed order: %v", err)
	}
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, quantity)

	err = service.UpdateOrderStatus(ctx, created.ID, OrderStatusCancelled)
	if !errors.Is(err, ErrInvalidStatusTransition) {
		t.Fatalf("cancel fulfilled order: got %v, want %v", err, ErrInvalidStatusTransition)
	}

	persisted, err := NewPostgresRepository(db).GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read order after rejected cancellation: %v", err)
	}
	if persisted.Status != OrderStatusFulfilled {
		t.Errorf("persisted order status = %s, want %s", persisted.Status, OrderStatusFulfilled)
	}
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, quantity)
}

func TestService_UpdateOrderStatus_CancelledOrderCannotTransition(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, quantity int32 = 10, 2
	if _, err := db.ExecContext(ctx,
		"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
		productID, physicalQuantity,
	); err != nil {
		t.Fatalf("stock product %d: %v", productID, err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: quantity},
	}, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create pending order: %v", err)
	}
	created := requireNewOrder(t, result)
	if err := service.UpdateOrderStatus(ctx, created.ID, OrderStatusCancelled); err != nil {
		t.Fatalf("cancel pending order: %v", err)
	}
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, 0)

	orderRepository := NewPostgresRepository(db)
	for _, nextStatus := range []OrderStatus{OrderStatusConfirmed, OrderStatusFulfilled, OrderStatusCancelled} {
		t.Run(string(nextStatus), func(t *testing.T) {
			err := service.UpdateOrderStatus(ctx, created.ID, nextStatus)
			if !errors.Is(err, ErrInvalidStatusTransition) {
				t.Fatalf("transition from cancelled to %s: got %v, want %v", nextStatus, err, ErrInvalidStatusTransition)
			}

			persisted, err := orderRepository.GetByID(ctx, created.ID)
			if err != nil {
				t.Fatalf("read order after rejected transition: %v", err)
			}
			if persisted.Status != OrderStatusCancelled {
				t.Errorf("persisted order status = %s, want %s", persisted.Status, OrderStatusCancelled)
			}
			assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, 0)
		})
	}
}

func TestService_UpdateOrderStatus_InvalidOrderID(t *testing.T) {
	// ID validation must return before the service needs a transaction manager.
	service := NewService(nil, nil)
	for _, orderID := range []int64{0, -1} {
		t.Run(fmt.Sprintf("order ID %d", orderID), func(t *testing.T) {
			err := service.UpdateOrderStatus(context.Background(), orderID, OrderStatusConfirmed)
			if !errors.Is(err, ErrInvalidOrderID) {
				t.Fatalf("update order status: got %v, want %v", err, ErrInvalidOrderID)
			}
		})
	}
}

func TestService_UpdateOrderStatus_OrderNotFound(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, quantity int32 = 10, 2
	if _, err := db.ExecContext(ctx,
		"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, $2)",
		productID, physicalQuantity,
	); err != nil {
		t.Fatalf("stock product %d: %v", productID, err)
	}

	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: quantity},
	}, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create pending order: %v", err)
	}
	created := requireNewOrder(t, result)
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, quantity)

	const missingOrderID int64 = math.MaxInt64
	err = service.UpdateOrderStatus(ctx, missingOrderID, OrderStatusConfirmed)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing order: got %v, want %v", err, ErrNotFound)
	}

	orderRepository := NewPostgresRepository(db)
	if _, err := orderRepository.GetByID(ctx, missingOrderID); !errors.Is(err, ErrNotFound) {
		t.Errorf("read missing order after update: got %v, want %v", err, ErrNotFound)
	}
	persisted, err := orderRepository.GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read existing order after update: %v", err)
	}
	if persisted.Status != OrderStatusPending {
		t.Errorf("existing order status = %s, want %s", persisted.Status, OrderStatusPending)
	}
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, quantity)
}

func TestService_UpdateOrderStatus_ConcurrentCancellation(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const physicalQuantity, existingReservation, quantity int32 = 10, 2, 2
	// Leave enough reserved stock for an accidental second release to succeed.
	if _, err := db.ExecContext(ctx, `
		INSERT INTO inventory (product_id, physical_quantity, reserved_quantity)
		VALUES ($1, $2, $3)`, productID, physicalQuantity, existingReservation); err != nil {
		t.Fatalf("stock product %d: %v", productID, err)
	}
	service := NewService(db, database.NewTransactionManager(db))
	result, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: quantity},
	}, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create pending order: %v", err)
	}
	created := requireNewOrder(t, result)
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, existingReservation+quantity)

	const attempts = 2
	start := make(chan struct{})
	results := make(chan error, attempts)
	var workers sync.WaitGroup
	workers.Add(attempts)
	for range attempts {
		go func() {
			defer workers.Done()
			<-start
			results <- service.UpdateOrderStatus(ctx, created.ID, OrderStatusCancelled)
		}()
	}
	close(start)
	workers.Wait()
	close(results)

	var succeeded, rejected int
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrInvalidStatusTransition):
			rejected++
		default:
			t.Errorf("cancel order: unexpected error %v", err)
		}
	}
	if succeeded != 1 || rejected != 1 {
		t.Errorf("got %d successful and %d rejected cancellations, want one of each", succeeded, rejected)
	}

	persisted, err := NewPostgresRepository(db).GetByID(ctx, created.ID)
	if err != nil {
		t.Fatalf("read order after concurrent cancellations: %v", err)
	}
	if persisted.Status != OrderStatusCancelled {
		t.Errorf("persisted order status = %s, want %s", persisted.Status, OrderStatusCancelled)
	}
	assertOrderValidationStock(t, ctx, db, productID, physicalQuantity, existingReservation)
}

func assertOrderValidationStock(t *testing.T, ctx context.Context, db *sql.DB, productID int64, physical, reserved int32) {
	t.Helper()
	stock, err := inventory.NewPostgresRepository(db).GetByProductID(ctx, productID)
	if err != nil {
		t.Fatalf("read inventory for product %d: %v", productID, err)
	}
	if stock.PhysicalQuantity != physical || stock.ReservedQuantity != reserved {
		t.Errorf("product %d: got physical %d and reserved %d, want physical %d and reserved %d",
			productID, stock.PhysicalQuantity, stock.ReservedQuantity, physical, reserved)
	}
}

func assertNoCustomerOrders(t *testing.T, ctx context.Context, db *sql.DB, customerID int64) {
	t.Helper()
	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM orders WHERE customer_id = $1", customerID).Scan(&count); err != nil {
		t.Fatalf("count orders for customer %d: %v", customerID, err)
	}
	if count != 0 {
		t.Errorf("customer %d: found %d orders, want 0", customerID, count)
	}
}

func cleanupOrderTestInventory(t *testing.T, db *sql.DB, productIDs []int64) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DELETE FROM inventory WHERE product_id = ANY($1)", productIDs); err != nil {
			t.Errorf("clean up test inventory: %v", err)
		}
	})
}

func TestService_GetOrder_Success(t *testing.T) {
	db := openOrderTestDB(t)
	customerID, productIDs := createOrderTestFixtures(t, db)
	cleanupOrderTestInventory(t, db, productIDs)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	productID := productIDs[0]
	const (
		unitPrice int64 = 250000
		quantity  int32 = 2
		wantTotal int64 = unitPrice * int64(quantity)
	)

	if _, err := db.ExecContext(ctx,
		"UPDATE products SET price = $2::numeric / 100 WHERE id = $1",
		productID, unitPrice,
	); err != nil {
		t.Fatalf("set product price: %v", err)
	}

	if _, err := db.ExecContext(ctx,
		"INSERT INTO inventory (product_id, physical_quantity) VALUES ($1, 10)",
		productID,
	); err != nil {
		t.Fatalf("stock product: %v", err)
	}

	service := NewService(db, database.NewTransactionManager(db))

	result, err := service.CreateOrder(ctx, customerID, []OrderItemInput{
		{ProductID: productID, Quantity: quantity},
	}, testIdempotencyKey(t))
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	created := requireNewOrder(t, result)

	got, err := service.GetOrder(ctx, created.ID)
	if err != nil {
		t.Fatalf("get order: %v", err)
	}

	if got.ID != created.ID ||
		got.CustomerID != customerID ||
		got.Status != OrderStatusPending ||
		got.TotalAmount != wantTotal {
		t.Errorf("retrieved order = %+v; unexpected order details", got)
	}

	if len(got.Items) != 1 {
		t.Fatalf("got %d items, want 1", len(got.Items))
	}

	item := got.Items[0]
	if item.ProductID != productID ||
		item.Quantity != quantity ||
		item.UnitPrice != unitPrice {
		t.Errorf("retrieved item = %+v; unexpected item details", item)
	}
}

func TestService_GetOrder_NotFound(t *testing.T) {
	db := openOrderTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	service := NewService(db, database.NewTransactionManager(db))

	const missingOrderID int64 = math.MaxInt64

	got, err := service.GetOrder(ctx, missingOrderID)

	if got != nil {
		t.Errorf("order = %+v, want nil", got)
	}

	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing order: got %v, want %v", err, ErrNotFound)
	}
}

func TestService_GetOrder_InvalidOrderID(t *testing.T) {
	service := NewService(nil, nil)

	for _, orderID := range []int64{0, -1} {
		t.Run(fmt.Sprintf("order ID %d", orderID), func(t *testing.T) {
			got, err := service.GetOrder(context.Background(), orderID)

			if got != nil {
				t.Errorf("order = %+v, want nil", got)
			}

			if !errors.Is(err, ErrInvalidOrderID) {
				t.Errorf("get order: got %v, want %v", err, ErrInvalidOrderID)
			}
		})
	}
}
