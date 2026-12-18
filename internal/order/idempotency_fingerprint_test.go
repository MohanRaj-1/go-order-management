package order

import (
	"slices"
	"testing"
)

func mustFingerprintRequest(t *testing.T, customerID int64, items []OrderItemInput) string {
	t.Helper()
	hash, err := fingerprintRequest(customerID, items)
	if err != nil {
		t.Fatalf("fingerprint request: %v", err)
	}
	return hash
}

func TestFingerprintRequest_DifferentItemOrder(t *testing.T) {
	first := OrderItemInput{ProductID: 1, Quantity: 2}
	second := OrderItemInput{ProductID: 2, Quantity: 3}

	original := mustFingerprintRequest(t, 10, []OrderItemInput{first, second})
	reordered := mustFingerprintRequest(t, 10, []OrderItemInput{second, first})
	if original != reordered {
		t.Errorf("reordering items changed the fingerprint from %q to %q", original, reordered)
	}
}

func TestFingerprintRequest_DifferentQuantity(t *testing.T) {
	original := mustFingerprintRequest(t, 10, []OrderItemInput{{ProductID: 1, Quantity: 2}})
	changed := mustFingerprintRequest(t, 10, []OrderItemInput{{ProductID: 1, Quantity: 3}})
	if original == changed {
		t.Error("changing the quantity should change the fingerprint")
	}
}

func TestFingerprintRequest_DifferentProductID(t *testing.T) {
	original := mustFingerprintRequest(t, 10, []OrderItemInput{{ProductID: 1, Quantity: 2}})
	changed := mustFingerprintRequest(t, 10, []OrderItemInput{{ProductID: 2, Quantity: 2}})
	if original == changed {
		t.Error("changing the product ID should change the fingerprint")
	}
}

func TestFingerprintRequest_DifferentCustomerID(t *testing.T) {
	items := []OrderItemInput{{ProductID: 1, Quantity: 2}}
	original := mustFingerprintRequest(t, 10, items)
	changed := mustFingerprintRequest(t, 11, items)
	if original == changed {
		t.Error("changing the customer ID should change the fingerprint")
	}
}

func TestFingerprintRequest_DoesNotModifyInput(t *testing.T) {
	items := []OrderItemInput{
		{ProductID: 2, Quantity: 3},
		{ProductID: 1, Quantity: 2},
	}

	original := slices.Clone(items)

	mustFingerprintRequest(t, 10, items)

	if !slices.Equal(items, original) {
		t.Errorf("fingerprintRequest modified input: got %+v, want %+v", items, original)
	}
}

func TestFingerprintRequest_EquivalentNormalizedRequests(t *testing.T) {
	first, err := normalizeItems([]OrderItemInput{
		{ProductID: 1, Quantity: 2},
		{ProductID: 2, Quantity: 3},
	})
	if err != nil {
		t.Fatalf("normalize first request: %v", err)
	}

	second, err := normalizeItems([]OrderItemInput{
		{ProductID: 2, Quantity: 3},
		{ProductID: 1, Quantity: 1},
		{ProductID: 1, Quantity: 1},
	})
	if err != nil {
		t.Fatalf("normalize second request: %v", err)
	}

	firstHash := mustFingerprintRequest(t, 10, first)
	secondHash := mustFingerprintRequest(t, 10, second)

	if firstHash != secondHash {
		t.Errorf("equivalent normalized requests produced different fingerprints: %q and %q", firstHash, secondHash)
	}
}
