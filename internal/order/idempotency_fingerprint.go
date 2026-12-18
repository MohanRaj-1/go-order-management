package order

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
)

type idempotencyRequestFingerprint struct {
	CustomerID int64                               `json:"customer_id"`
	Items      []idempotencyRequestFingerprintItem `json:"items"`
}

type idempotencyRequestFingerprintItem struct {
	ProductID int64 `json:"product_id"`
	Quantity  int32 `json:"quantity"`
}

// fingerprintRequest generates a stable SHA-256 fingerprint for a normalized order request.
func fingerprintRequest(
	customerID int64,
	items []OrderItemInput,
) (string, error) {
	canonicalItems := slices.Clone(items)

	slices.SortFunc(canonicalItems, func(a, b OrderItemInput) int {
		switch {
		case a.ProductID < b.ProductID:
			return -1
		case a.ProductID > b.ProductID:
			return 1
		default:
			return 0
		}
	})

	fingerprint := idempotencyRequestFingerprint{
		CustomerID: customerID,
		Items:      make([]idempotencyRequestFingerprintItem, 0, len(canonicalItems)),
	}

	for _, item := range canonicalItems {
		fingerprint.Items = append(
			fingerprint.Items,
			idempotencyRequestFingerprintItem{
				ProductID: item.ProductID,
				Quantity:  item.Quantity,
			},
		)
	}

	payload, err := json.Marshal(fingerprint)
	if err != nil {
		return "", err
	}

	hash := sha256.Sum256(payload)
	return hex.EncodeToString(hash[:]), nil
}
