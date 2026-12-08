package handler

import (
	"net/http"
	"strconv"

	"bookstore/model"

	"github.com/labstack/echo/v4"
)

// ListReviews returns every review of a book.
func (h *Handler) ListReviews(c echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, newError(err))
	}
	return c.JSON(http.StatusOK, h.store.Reviews(uint(id)))
}

// AddReview rates a book from 1 to 5.
func (h *Handler) AddReview(c echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, newError(err))
	}
	if _, err := h.store.Get(uint(id)); err != nil {
		return echo.NewHTTPError(http.StatusNotFound, "book not found")
	}
	var req reviewCreateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusUnprocessableEntity, newError(err))
	}
	r := model.Review{BookID: uint(id), Rating: req.Rating, Comment: req.Comment}
	h.store.AddReview(&r)
	return c.JSON(http.StatusCreated, r)
}
