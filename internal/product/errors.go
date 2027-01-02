package product

import "errors"

var (
	ErrDuplicateSKU = errors.New("product SKU already exists")
	ErrInvalidSKU   = errors.New("invalid product SKU")
	ErrInvalidName  = errors.New("invalid product name")
	ErrInvalidPrice = errors.New("invalid product price")
	ErrNotFound     = errors.New("product not found")
)
