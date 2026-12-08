package controllers

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"inventory/models"

	"github.com/gofiber/fiber/v2"
)

var (
	mu     sync.Mutex
	nextID = 1
	items  = map[int]*models.Item{}
)

// ListItems returns a page of items.
func ListItems(c *fiber.Ctx) error {
	page := c.QueryInt("page", 1)
	size := c.QueryInt("size", 20)
	mu.Lock()
	defer mu.Unlock()
	all := make([]models.Item, 0, len(items))
	for _, it := range items {
		all = append(all, *it)
	}
	start := (page - 1) * size
	if start > len(all) {
		start = len(all)
	}
	end := start + size
	if end > len(all) {
		end = len(all)
	}
	return c.JSON(fiber.Map{"error": false, "count": len(all), "items": all[start:end]})
}

// GetItem returns one item.
func GetItem(c *fiber.Ctx) error {
	id, err := c.ParamsInt("id")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": true, "msg": err.Error()})
	}
	mu.Lock()
	defer mu.Unlock()
	it, ok := items[id]
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": true, "msg": "item not found"})
	}
	return c.JSON(fiber.Map{"error": false, "item": it})
}

// CreateItem adds an item to the inventory.
func CreateItem(c *fiber.Ctx) error {
	item := &models.Item{}
	if err := c.BodyParser(item); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": true, "msg": err.Error()})
	}
	mu.Lock()
	defer mu.Unlock()
	item.ID = nextID
	item.UpdatedAt = time.Now()
	nextID++
	items[item.ID] = item
	return c.Status(fiber.StatusCreated).JSON(fiber.Map{"error": false, "item": item})
}

// UpdateItem replaces an item.
func UpdateItem(c *fiber.Ctx) error {
	id, err := c.ParamsInt("id")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": true, "msg": err.Error()})
	}
	item := &models.Item{}
	if err := c.BodyParser(item); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": true, "msg": err.Error()})
	}
	mu.Lock()
	defer mu.Unlock()
	if _, ok := items[id]; !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": true, "msg": "item not found"})
	}
	item.ID = id
	item.UpdatedAt = time.Now()
	items[id] = item
	return c.JSON(fiber.Map{"error": false, "item": item})
}

// DeleteItem removes an item.
func DeleteItem(c *fiber.Ctx) error {
	id, err := c.ParamsInt("id")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": true, "msg": err.Error()})
	}
	mu.Lock()
	defer mu.Unlock()
	if _, ok := items[id]; !ok {
		return fiber.NewError(fiber.StatusNotFound, "item not found")
	}
	delete(items, id)
	return c.SendStatus(fiber.StatusNoContent)
}

// AdjustStock adds or removes units of an item.
func AdjustStock(c *fiber.Ctx) error {
	id, err := c.ParamsInt("id")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": true, "msg": err.Error()})
	}
	var adj models.StockAdjustment
	if err := c.BodyParser(&adj); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": true, "msg": err.Error()})
	}
	mu.Lock()
	defer mu.Unlock()
	it, ok := items[id]
	if !ok {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": true, "msg": "item not found"})
	}
	if it.Quantity+adj.Delta < 0 {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": true, "msg": "insufficient stock"})
	}
	it.Quantity += adj.Delta
	it.UpdatedAt = time.Now()
	return c.JSON(fiber.Map{"error": false, "item": it})
}

// ExportItems returns the whole inventory as CSV.
func ExportItems(c *fiber.Ctx) error {
	mu.Lock()
	defer mu.Unlock()
	var b strings.Builder
	b.WriteString("id,sku,name,quantity,status\n")
	for _, it := range items {
		fmt.Fprintf(&b, "%d,%s,%s,%d,%s\n", it.ID, it.SKU, it.Name, it.Quantity, it.Status)
	}
	c.Set("Content-Type", "text/csv")
	c.Set("Content-Disposition", `attachment; filename="inventory.csv"`)
	return c.SendString(b.String())
}
