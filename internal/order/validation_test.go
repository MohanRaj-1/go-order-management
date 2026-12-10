package order

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestValidateCustomerID(t *testing.T) {
	tests := []struct {
		name       string
		customerID int64
		wantErr    error
	}{
		{
			name:       "valid customer ID",
			customerID: 1,
		},
		{
			name:       "zero customer ID",
			customerID: 0,
			wantErr:    ErrInvalidCustomerID,
		},
		{
			name:       "negative customer ID",
			customerID: -1,
			wantErr:    ErrInvalidCustomerID,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCustomerID(tt.customerID)

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("validateCustomerID() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestNormalizeItems(t *testing.T) {
	tests := []struct {
		name    string
		items   []OrderItemInput
		want    []OrderItemInput
		wantErr error
	}{
		{
			name: "single item",
			items: []OrderItemInput{
				{ProductID: 1, Quantity: 2},
			},
			want: []OrderItemInput{
				{ProductID: 1, Quantity: 2},
			},
		},
		{
			name: "combine duplicate products",
			items: []OrderItemInput{
				{ProductID: 1, Quantity: 2},
				{ProductID: 2, Quantity: 1},
				{ProductID: 1, Quantity: 3},
			},
			want: []OrderItemInput{
				{ProductID: 1, Quantity: 5},
				{ProductID: 2, Quantity: 1},
			},
		},
		{
			name:    "empty order",
			wantErr: ErrEmptyOrder,
		},
		{
			name: "invalid product ID",
			items: []OrderItemInput{
				{ProductID: 0, Quantity: 1},
			},
			wantErr: ErrInvalidProductID,
		},
		{
			name: "invalid quantity",
			items: []OrderItemInput{
				{ProductID: 1, Quantity: 0},
			},
			wantErr: ErrInvalidQuantity,
		},
		{
			name: "negative quantity",
			items: []OrderItemInput{
				{ProductID: 1, Quantity: -1},
			},
			wantErr: ErrInvalidQuantity,
		},
		{
			name: "combined quantity overflow",
			items: []OrderItemInput{
				{ProductID: 1, Quantity: math.MaxInt32},
				{ProductID: 1, Quantity: 1},
			},
			wantErr: ErrQuantityOverflow,
		},
		{
			name: "preserve first occurrence order",
			items: []OrderItemInput{
				{ProductID: 3, Quantity: 1},
				{ProductID: 1, Quantity: 2},
				{ProductID: 3, Quantity: 4},
				{ProductID: 2, Quantity: 1},
			},
			want: []OrderItemInput{
				{ProductID: 3, Quantity: 5},
				{ProductID: 1, Quantity: 2},
				{ProductID: 2, Quantity: 1},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeItems(tt.items)

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("normalizeItems() error = %v, want %v", err, tt.wantErr)
			}

			if tt.wantErr != nil {
				return
			}

			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("normalizeItems() = %#v, want %#v", got, tt.want)
			}
		})
	}
}
