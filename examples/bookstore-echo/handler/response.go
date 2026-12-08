package handler

import "bookstore/model"

type bookResponse struct {
	Book *model.Book `json:"book"`
}

func newBookResponse(b *model.Book) *bookResponse {
	return &bookResponse{Book: b}
}

type bookListResponse struct {
	Books []model.Book `json:"books"`
	Count int          `json:"count"`
}

func newBookListResponse(books []model.Book) *bookListResponse {
	return &bookListResponse{Books: books, Count: len(books)}
}

// Error is the body of every non-2xx response.
type Error struct {
	Errors map[string]interface{} `json:"errors"`
}

func newError(err error) Error {
	return Error{Errors: map[string]interface{}{"body": err.Error()}}
}
