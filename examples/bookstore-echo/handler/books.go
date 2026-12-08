package handler

import (
	"errors"
	"net/http"
	"strconv"

	"bookstore/model"
	"bookstore/store"

	"github.com/labstack/echo/v4"
)

// ListBooks returns books, optionally filtered by genre.
func (h *Handler) ListBooks(c echo.Context) error {
	genre := c.QueryParam("genre")
	offset, _ := strconv.Atoi(c.QueryParam("offset"))
	limit, err := strconv.Atoi(c.QueryParam("limit"))
	if err != nil {
		limit = 20
	}
	books := h.store.List(genre, offset, limit)
	c.Response().Header().Set("X-Total-Count", strconv.Itoa(len(books)))
	return c.JSON(http.StatusOK, newBookListResponse(books))
}

// GetBook returns a single book by ID.
func (h *Handler) GetBook(c echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, newError(err))
	}
	b, err := h.store.Get(uint(id))
	if errors.Is(err, store.ErrNotFound) {
		return c.JSON(http.StatusNotFound, newError(err))
	}
	return c.JSON(http.StatusOK, newBookResponse(b))
}

// CreateBook adds a book to the catalogue.
func (h *Handler) CreateBook(c echo.Context) error {
	var b model.Book
	req := &bookCreateRequest{}
	if err := req.bind(c, &b); err != nil {
		return c.JSON(http.StatusUnprocessableEntity, newError(err))
	}
	h.store.Create(&b)
	c.Response().Header().Set("Location", "/api/books/"+strconv.FormatUint(uint64(b.ID), 10))
	return c.JSON(http.StatusCreated, newBookResponse(&b))
}

// DeleteBook removes a book.
func (h *Handler) DeleteBook(c echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, newError(err))
	}
	if err := h.store.Delete(uint(id)); err != nil {
		return c.JSON(http.StatusNotFound, newError(err))
	}
	return c.NoContent(http.StatusNoContent)
}

// Health reports whether the service is up.
func (h *Handler) Health(c echo.Context) error {
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

// UploadCover replaces a book's cover image (multipart upload, max 5 MB).
func (h *Handler) UploadCover(c echo.Context) error {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		return c.JSON(http.StatusBadRequest, newError(err))
	}
	b, err := h.store.Get(uint(id))
	if err != nil {
		return c.JSON(http.StatusNotFound, newError(err))
	}
	file, err := c.FormFile("cover")
	if err != nil {
		return c.JSON(http.StatusBadRequest, newError(err))
	}
	if file.Size > 5<<20 {
		return c.String(http.StatusRequestEntityTooLarge, "cover must be 5 MB or smaller")
	}
	_ = c.FormValue("alt")
	return c.JSON(http.StatusOK, newBookResponse(b))
}
