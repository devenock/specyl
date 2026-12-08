package store

import (
	"errors"
	"sync"
	"time"

	"bookstore/model"
)

var ErrNotFound = errors.New("not found")

// Memory is an in-memory book store.
type Memory struct {
	mu      sync.Mutex
	nextID  uint
	books   map[uint]*model.Book
	reviews map[uint][]model.Review
}

func NewMemory() *Memory {
	return &Memory{nextID: 1, books: map[uint]*model.Book{}, reviews: map[uint][]model.Review{}}
}

func (m *Memory) List(genre string, offset, limit int) []model.Book {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []model.Book
	for _, b := range m.books {
		if genre == "" || string(b.Genre) == genre {
			out = append(out, *b)
		}
	}
	if offset > len(out) {
		return nil
	}
	out = out[offset:]
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out
}

func (m *Memory) Get(id uint) (*model.Book, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.books[id]
	if !ok {
		return nil, ErrNotFound
	}
	return b, nil
}

func (m *Memory) Create(b *model.Book) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b.ID = m.nextID
	b.CreatedAt = time.Now()
	m.nextID++
	m.books[b.ID] = b
}

func (m *Memory) Delete(id uint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.books[id]; !ok {
		return ErrNotFound
	}
	delete(m.books, id)
	return nil
}

func (m *Memory) AddReview(r *model.Review) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.ID = uint(len(m.reviews[r.BookID]) + 1)
	m.reviews[r.BookID] = append(m.reviews[r.BookID], *r)
}

func (m *Memory) Reviews(bookID uint) []model.Review {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reviews[bookID]
}
