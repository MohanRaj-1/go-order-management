-- +goose Up
CREATE TABLE order_idempotency (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    customer_id BIGINT NOT NULL,
    idempotency_key VARCHAR(255) NOT NULL,
    request_hash VARCHAR(64) NOT NULL,
    order_id BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    expires_at TIMESTAMPTZ NOT NULL DEFAULT (CURRENT_TIMESTAMP + INTERVAL '24 hours'),

    CONSTRAINT order_idempotency_customer_key_unique
        UNIQUE (customer_id, idempotency_key),

    CONSTRAINT order_idempotency_customer_fk
        FOREIGN KEY (customer_id)
        REFERENCES customers(id)
        ON DELETE RESTRICT,

    CONSTRAINT order_idempotency_order_fk
        FOREIGN KEY (order_id)
        REFERENCES orders(id)
        ON DELETE RESTRICT,

    CONSTRAINT order_idempotency_key_not_empty
        CHECK (BTRIM(idempotency_key) <> ''),

    CONSTRAINT order_idempotency_request_hash_valid
        CHECK (request_hash ~ '^[0-9A-Fa-f]{64}$'),

    CONSTRAINT order_idempotency_expiry_valid
        CHECK (expires_at > created_at)
);


-- +goose Down
DROP TABLE order_idempotency;
