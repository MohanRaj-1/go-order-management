
-- +goose Up

ALTER TABLE orders
ADD COLUMN total_amount NUMERIC(19,2);

-- Backfill totals for existing orders.
UPDATE orders o
SET total_amount = COALESCE(
    (
        SELECT SUM(oi.quantity * oi.unit_price)
        FROM order_items oi
        WHERE oi.order_id = o.id
    ),
    0
);

ALTER TABLE orders
ALTER COLUMN total_amount SET NOT NULL;

ALTER TABLE orders
ADD CONSTRAINT orders_total_amount_nonnegative
CHECK (total_amount >= 0);


-- +goose Down

ALTER TABLE orders
DROP CONSTRAINT orders_total_amount_nonnegative;

ALTER TABLE orders
DROP COLUMN total_amount;
