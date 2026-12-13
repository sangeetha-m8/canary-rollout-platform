package main

import (
	"fmt"
	"sync"
	"time"
)

// Order is a placed food order.
type Order struct {
	ID           string    `json:"id"`
	RestaurantID string    `json:"restaurant_id"`
	Items        []string  `json:"items"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
}

// Store is a bounded in-memory order store. The oldest orders are evicted
// once max is reached, so a long-running load generator can't exhaust memory.
type Store struct {
	mu     sync.Mutex
	max    int
	seq    uint64
	orders map[string]Order
	fifo   []string
}

// NewStore returns a store holding at most max orders (minimum 1).
func NewStore(max int) *Store {
	if max < 1 {
		max = 1
	}
	return &Store{max: max, orders: make(map[string]Order)}
}

// Create stores and returns a new order.
func (s *Store) Create(restaurantID string, items []string) Order {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	o := Order{
		ID:           fmt.Sprintf("ord_%06d", s.seq),
		RestaurantID: restaurantID,
		Items:        append([]string(nil), items...),
		Status:       "placed",
		CreatedAt:    time.Now().UTC(),
	}
	s.orders[o.ID] = o
	s.fifo = append(s.fifo, o.ID)

	for len(s.fifo) > s.max {
		delete(s.orders, s.fifo[0])
		s.fifo = s.fifo[1:]
	}
	return o
}

// Get returns the order with the given id.
func (s *Store) Get(id string) (Order, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.orders[id]
	return o, ok
}
