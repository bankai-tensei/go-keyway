// Package memory is the reference implementation of the repository
// contract (internal/repository/contracttest) and the repository test double
// for service and handler tests.
//
// It behaves exactly as the contract says and is stricter than the real
// stores in one way: it rejects input the service layer must never send
// (a Limit outside [1, domain.MaxLimit], a time that is not
// domain.NormalizeTime'd or is outside domain.TimeInRange) with a
// non-domain error, so such service bugs
// surface as test failures instead of store-specific behaviour.
package memory

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// Repo is a concurrency-safe in-memory repository for entities of type T,
// a struct with exported fields (a domain entity).
type Repo[T any] struct {
	id    func(T) uuid.UUID
	mu    sync.RWMutex
	items map[uuid.UUID]T
}

// New returns an empty Repo. id returns an entity's ID.
func New[T any](id func(T) uuid.UUID) *Repo[T] {
	return &Repo[T]{id: id, items: map[uuid.UUID]T{}}
}

// Create stores item. An existing ID → domain.ErrConflict.
func (r *Repo[T]) Create(_ context.Context, item T) error {
	if err := checkTimes(item); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.id(item)
	if _, ok := r.items[id]; ok {
		return fmt.Errorf("memory: create %s: %w", id, domain.ErrConflict)
	}
	r.items[id] = clone(item)
	return nil
}

// Get returns the item with the given ID, or domain.ErrNotFound.
func (r *Repo[T]) Get(_ context.Context, id uuid.UUID) (T, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	item, ok := r.items[id]
	if !ok {
		var zero T
		return zero, fmt.Errorf("memory: get %s: %w", id, domain.ErrNotFound)
	}
	return clone(item), nil
}

// List returns one page of items in descending ID order.
func (r *Repo[T]) List(ctx context.Context, p domain.ListParams) (domain.Page[T], error) {
	return r.ListWhere(ctx, p, nil)
}

// ListWhere is List over the items for which keep returns true (every item
// if keep is nil): the same order (ID descending), page size, NextCursor
// (non-empty only when a kept item follows) and keyset cursor (the next
// page starts below the cursor's ID, even if that item was deleted or no
// longer matches), and the same rejection of a Limit outside
// [1, domain.MaxLimit] and of a bad cursor (domain.ErrInvalidCursor).
//
// It is not part of the repository contract. Test doubles of hand-written
// filtered lists (internal/service/servicetest, docs/agents/extending.md
// 「service の依存を増やす」) answer with it instead of re-implementing the paging:
//
//	func (x *Favorites) ListFavoritesByUser(ctx context.Context, email string, p domain.ListParams) (domain.Page[domain.Favorite], error) {
//		return x.Repo.ListWhere(ctx, p, func(f domain.Favorite) bool { return f.UserEmail == email })
//	}
//
// keep receives a copy and runs with the Repo locked: it must not call
// the Repo.
func (r *Repo[T]) ListWhere(_ context.Context, p domain.ListParams, keep func(T) bool) (domain.Page[T], error) {
	if p.Limit < 1 || p.Limit > domain.MaxLimit {
		return domain.Page[T]{}, fmt.Errorf("memory: list: Limit %d is outside [1, %d]; the service must clamp it", p.Limit, domain.MaxLimit)
	}
	after, hasCursor, err := p.After()
	if err != nil {
		return domain.Page[T]{}, fmt.Errorf("memory: list: %w", err)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]uuid.UUID, 0, len(r.items))
	for id, item := range r.items {
		if hasCursor && bytes.Compare(id[:], after[:]) >= 0 {
			continue
		}
		if keep != nil && !keep(clone(item)) {
			continue
		}
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(b[:], a[:]) })
	fetched := make([]T, 0, min(len(ids), p.Limit+1))
	for _, id := range ids[:min(len(ids), p.Limit+1)] {
		fetched = append(fetched, clone(r.items[id]))
	}
	return domain.NewPage(fetched, p.Limit, r.id), nil
}

// Update replaces every field of an existing item, or returns
// domain.ErrNotFound without creating it.
func (r *Repo[T]) Update(_ context.Context, item T) error {
	if err := checkTimes(item); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.id(item)
	if _, ok := r.items[id]; !ok {
		return fmt.Errorf("memory: update %s: %w", id, domain.ErrNotFound)
	}
	r.items[id] = clone(item)
	return nil
}

// Delete removes the item with the given ID, or returns domain.ErrNotFound.
func (r *Repo[T]) Delete(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[id]; !ok {
		return fmt.Errorf("memory: delete %s: %w", id, domain.ErrNotFound)
	}
	delete(r.items, id)
	return nil
}

// All returns a copy of every item in descending ID order (the List
// order). It is not part of the repository contract: test doubles of
// hand-written repository methods (internal/service/servicetest, docs/agents/extending.md
// 「テストダブル」) embed a Repo and answer their queries from All.
func (r *Repo[T]) All() []T {
	r.mu.RLock()
	defer r.mu.RUnlock()
	items := make([]T, 0, len(r.items))
	for _, item := range r.items {
		items = append(items, clone(item))
	}
	slices.SortFunc(items, func(a, b T) int {
		ia, ib := r.id(a), r.id(b)
		return bytes.Compare(ib[:], ia[:])
	})
	return items
}

// Reset removes every item.
func (r *Repo[T]) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	clear(r.items)
}

// clone copies item and the values its pointer fields point to, so neither
// the caller nor the store can change the other's copy (a real store
// shares no memory with its callers either).
func clone[T any](item T) T {
	v := reflect.ValueOf(&item).Elem()
	if v.Kind() != reflect.Struct {
		return item
	}
	for i := range v.NumField() {
		f := v.Field(i)
		if f.Kind() == reflect.Pointer && !f.IsNil() && f.CanSet() {
			p := reflect.New(f.Type().Elem())
			p.Elem().Set(f.Elem())
			f.Set(p)
		}
	}
	return item
}

// checkTimes rejects times the service should have normalized or rejected.
func checkTimes[T any](item T) error {
	v := reflect.ValueOf(item)
	if v.Kind() != reflect.Struct {
		return nil
	}
	for i := range v.NumField() {
		if !v.Type().Field(i).IsExported() {
			continue
		}
		var t *time.Time
		switch x := v.Field(i).Interface().(type) {
		case time.Time:
			t = &x
		case *time.Time:
			t = x
		}
		if t != nil && !domain.IsNormalizedTime(*t) {
			return fmt.Errorf("memory: %s = %s is not normalized; the service must apply domain.NormalizeTime", v.Type().Field(i).Name, t.Format(time.RFC3339Nano))
		}
		if t != nil && !domain.TimeInRange(*t) {
			return fmt.Errorf("memory: %s = %s is outside years %d..%d; the service must reject it with domain.CheckTime", v.Type().Field(i).Name, t, domain.MinTimeYear, domain.MaxTimeYear)
		}
	}
	return nil
}
