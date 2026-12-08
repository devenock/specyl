package models

import "time"

// Status is an item's availability.
type Status string

const (
	StatusActive       Status = "active"
	StatusDiscontinued Status = "discontinued"
)

type Item struct {
	ID        int       `json:"id"`
	SKU       string    `json:"sku" validate:"required,min=3,max=32"`
	Name      string    `json:"name" validate:"required"`
	Quantity  int       `json:"quantity" validate:"gte=0"`
	Status    Status    `json:"status" validate:"oneof=active discontinued"`
	Tags      []string  `json:"tags,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type StockAdjustment struct {
	Delta  int    `json:"delta" validate:"required"`
	Reason string `json:"reason" validate:"required,max=140"`
}

type Credentials struct {
	Username string `json:"username" validate:"required"`
	Password string `json:"password" validate:"required,min=8"`
}
