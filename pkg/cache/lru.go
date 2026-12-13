package cache

import (
	"container/list"
	"errors"
	"sync"
	"time"
)

var ErrInvalidCapacity = errors.New("cache: capacity must be positive")

type options struct {
	ttl time.Duration
	now func() time.Time
}

type Option func(*options)

// WithTTL makes entries expire after the specified duration.
func WithTTL(ttl time.Duration) Option {
	return func(o *options) {
		if ttl > 0 {
			o.ttl = ttl
		}
	}
}

// WithClock replaces the default time source.
func WithClock(now func() time.Time) Option {
	return func(o *options) {
		if now != nil {
			o.now = now
		}
	}
}

type entry[K comparable, V any] struct {
	key       K
	value     V
	expiresAt time.Time
}

// LRU is a fixed-capacity least-recently-used cache.
// It is safe for concurrent use.
// Expiration is lazy: Len and Keys include expired entries
// until they are removed by Get or eviction.
type LRU[K comparable, V any] struct {
	mu       sync.Mutex
	capacity int
	items    map[K]*list.Element
	order    *list.List
	ttl      time.Duration
	now      func() time.Time
}

var _ Cache[string, int] = (*LRU[string, int])(nil)

func NewLRU[K comparable, V any](
	capacity int,
	opts ...Option,
) (*LRU[K, V], error) {
	if capacity <= 0 {
		return nil, ErrInvalidCapacity
	}

	cfg := options{
		now: time.Now,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return &LRU[K, V]{
		capacity: capacity,
		items:    make(map[K]*list.Element, capacity),
		order:    list.New(),
		ttl:      cfg.ttl,
		now:      cfg.now,
	}, nil
}

func (c *LRU[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var zero V

	element, ok := c.items[key]
	if !ok {
		return zero, false
	}

	item := element.Value.(entry[K, V])

	if c.ttl > 0 && !c.now().Before(item.expiresAt) {
		c.order.Remove(element)
		delete(c.items, key)
		return zero, false
	}

	c.order.MoveToFront(element)

	return item.value, true
}

func (c *LRU[K, V]) Put(key K, value V) {
	c.mu.Lock()
	defer c.mu.Unlock()

	item := entry[K, V]{
		key:   key,
		value: value,
	}

	if c.ttl > 0 {
		item.expiresAt = c.now().Add(c.ttl)
	}

	if element, ok := c.items[key]; ok {
		element.Value = item
		c.order.MoveToFront(element)
		return
	}

	if c.order.Len() == c.capacity {
		oldest := c.order.Back()
		delete(c.items, oldest.Value.(entry[K, V]).key)
		c.order.Remove(oldest)
	}

	element := c.order.PushFront(item)
	c.items[key] = element
}

func (c *LRU[K, V]) Delete(key K) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if element, ok := c.items[key]; ok {
		c.order.Remove(element)
		delete(c.items, key)
	}
}

func (c *LRU[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.order.Len()
}

func (c *LRU[K, V]) Keys() []K {
	c.mu.Lock()
	defer c.mu.Unlock()

	keys := make([]K, 0, c.order.Len())

	for element := c.order.Front(); element != nil; element = element.Next() {
		keys = append(keys, element.Value.(entry[K, V]).key)
	}

	return keys
}
