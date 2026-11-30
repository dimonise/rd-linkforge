package link

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

type generatorTestStore struct {
	NoopStore
	mu      sync.Mutex
	nextID  uint64
	codes   map[string]Link
	creates int
}

func newGeneratorTestStore() *generatorTestStore {
	return &generatorTestStore{
		nextID: 100,
		codes:  make(map[string]Link),
	}
}

func (s *generatorTestStore) Create(
	ctx context.Context,
	l Link,
) (Link, error) {
	if err := ctx.Err(); err != nil {
		return Link{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.creates++

	if l.ID != 0 {
		return Link{}, fmt.Errorf("expected ID 0, got %d", l.ID)
	}

	if _, exists := s.codes[l.Code]; exists {
		return Link{}, ErrAliasTaken
	}

	l.ID = s.nextID
	s.nextID++
	s.codes[l.Code] = l

	return l, nil
}

type testCodeGenerator struct {
	mu    sync.Mutex
	codes []string
	err   error
	calls int
}

func (g *testCodeGenerator) Next() (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.calls++

	if g.err != nil {
		return "", g.err
	}

	if len(g.codes) > 0 {
		code := g.codes[0]
		g.codes = g.codes[1:]
		return code, nil
	}

	return fmt.Sprintf("g%05d", g.calls), nil
}

func TestServiceGeneratedCodeAndStoreID(t *testing.T) {
	st := newGeneratorTestStore()
	g := &testCodeGenerator{codes: []string{"abc123"}}

	svc := NewService(st, WithCodeGenerator(g))

	got, err := svc.Shorten(context.Background(), ShortenRequest{
		Target:  "https://example.com",
		OwnerID: "u1",
	})

	if err != nil {
		t.Fatal(err)
	}

	if got.ID != 100 || got.Code != "abc123" {
		t.Errorf("unexpected link: %+v", got)
	}

	if g.calls != 1 || st.creates != 1 {
		t.Errorf("generator calls = %d, creates = %d", g.calls, st.creates)
	}
}

func TestServiceGeneratedCodeRetriesCollision(t *testing.T) {
	st := newGeneratorTestStore()
	st.codes["taken"] = Link{Code: "taken"}

	g := &testCodeGenerator{
		codes: []string{"taken", "taken", "free"},
	}

	svc := NewService(st, WithCodeGenerator(g))

	got, err := svc.Shorten(context.Background(), ShortenRequest{
		Target:  "https://example.com",
		OwnerID: "u1",
	})

	if err != nil {
		t.Fatal(err)
	}

	if got.Code != "free" || got.ID != 100 {
		t.Errorf("unexpected link: %+v", got)
	}

	if g.calls != 3 || st.creates != 3 {
		t.Errorf("generator calls = %d, creates = %d", g.calls, st.creates)
	}
}

func TestServiceGeneratedCodeExhaustsRetries(t *testing.T) {
	st := newGeneratorTestStore()
	st.codes["taken"] = Link{Code: "taken"}

	g := &testCodeGenerator{
		codes: []string{"taken", "taken", "taken", "free"},
	}

	svc := NewService(st, WithCodeGenerator(g))

	_, err := svc.Shorten(context.Background(), ShortenRequest{
		Target:  "https://example.com",
		OwnerID: "u1",
	})

	if !errors.Is(err, ErrAliasTaken) {
		t.Errorf("err = %v, want ErrAliasTaken", err)
	}

	if g.calls != 3 || st.creates != 3 {
		t.Errorf("generator calls = %d, creates = %d", g.calls, st.creates)
	}
}

func TestServiceCustomAliasSkipsGenerator(t *testing.T) {
	st := newGeneratorTestStore()
	g := &testCodeGenerator{}

	svc := NewService(st, WithCodeGenerator(g))

	req := ShortenRequest{
		Target:  "https://example.com",
		OwnerID: "u1",
		Alias:   "custom",
	}

	got, err := svc.Shorten(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}

	if got.Code != "custom" || got.ID != 100 {
		t.Errorf("unexpected link: %+v", got)
	}

	_, err = svc.Shorten(context.Background(), req)

	var aliasErr *AliasError

	if !errors.As(err, &aliasErr) ||
		!errors.Is(err, ErrAliasTaken) {
		t.Errorf("err = %v, want AliasError wrapping ErrAliasTaken", err)
	}

	if g.calls != 0 {
		t.Errorf("generator called %d times", g.calls)
	}

	if st.creates != 2 {
		t.Errorf("creates = %d, want 2", st.creates)
	}
}

func TestServiceGeneratorError(t *testing.T) {
	st := newGeneratorTestStore()
	wantErr := errors.New("generator failure")

	g := &testCodeGenerator{err: wantErr}
	svc := NewService(st, WithCodeGenerator(g))

	_, err := svc.Shorten(context.Background(), ShortenRequest{
		Target:  "https://example.com",
		OwnerID: "u1",
	})

	if !errors.Is(err, wantErr) || err == wantErr {
		t.Errorf("err = %v, want wrapped generator error", err)
	}

	if g.calls != 1 || st.creates != 0 {
		t.Errorf("generator calls = %d, creates = %d", g.calls, st.creates)
	}
}

func TestServiceConcurrentShortenWithGenerator(t *testing.T) {
	const workers = 100

	st := newGeneratorTestStore()
	g := &testCodeGenerator{}

	svc := NewService(st, WithCodeGenerator(g))

	var wg sync.WaitGroup
	results := make(chan Link, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			l, err := svc.Shorten(
				context.Background(),
				ShortenRequest{
					Target:  "https://example.com",
					OwnerID: "u1",
				},
			)

			if err != nil {
				t.Errorf("Shorten: %v", err)
				return
			}

			results <- l
		}()
	}

	wg.Wait()
	close(results)

	ids := make(map[uint64]bool)
	codes := make(map[string]bool)

	for l := range results {
		if l.ID == 0 || ids[l.ID] {
			t.Errorf("invalid or duplicate ID: %d", l.ID)
		}

		if l.Code == "" || codes[l.Code] {
			t.Errorf("invalid or duplicate code: %q", l.Code)
		}

		ids[l.ID] = true
		codes[l.Code] = true
	}

	if len(ids) != workers || len(codes) != workers {
		t.Errorf("unique IDs = %d, codes = %d, want %d",
			len(ids), len(codes), workers)
	}

	if st.creates != workers || g.calls != workers {
		t.Errorf("creates = %d, generator calls = %d",
			st.creates, g.calls)
	}
}
