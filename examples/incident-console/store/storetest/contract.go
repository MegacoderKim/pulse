// Package storetest provides shared behavioral contract tests executed across
// MemoryStore, SQLStore, real PostgreSQL (adapters/postgres), and read-only
// HTTPStore connectors.
package storetest

import (
	"context"
	"testing"

	"github.com/MegacoderKim/pulse/examples/incident-console/store"
)

// RunReadOnlyContract verifies the shared read-only conventions across any
// store.Repository adapter: bounded pagination, severity filter normalization,
// out-of-range page clamping, and request context cancellation.
func RunReadOnlyContract(t *testing.T, newRepo func(t *testing.T) store.Repository) {
	t.Helper()

	t.Run("bounded_pagination_and_order", func(t *testing.T) {
		repo := newRepo(t)
		ctx := context.Background()

		p1, err := repo.List(ctx, store.ListFilter{Severity: "all", Page: 1, PageSize: 2})
		if err != nil {
			t.Fatalf("List page 1: %v", err)
		}
		if p1.Total != 6 || p1.TotalPages != 3 || p1.Page != 1 || p1.PageSize != 2 || !p1.HasNext || p1.HasPrev || len(p1.Items) != 2 || p1.Items[0].ID != "INC-101" {
			t.Fatalf("unexpected page 1: %+v", p1)
		}

		p3, err := repo.List(ctx, store.ListFilter{Severity: "all", Page: 3, PageSize: 2})
		if err != nil {
			t.Fatalf("List page 3: %v", err)
		}
		if p3.Page != 3 || p3.HasNext || !p3.HasPrev || len(p3.Items) != 2 || p3.Items[1].ID != "INC-106" {
			t.Fatalf("unexpected page 3: %+v", p3)
		}
	})

	t.Run("severity_filter_and_normalization", func(t *testing.T) {
		repo := newRepo(t)
		ctx := context.Background()

		sev1, err := repo.List(ctx, store.ListFilter{Severity: "SEV-1", Page: 1, PageSize: 10})
		if err != nil {
			t.Fatalf("List SEV-1: %v", err)
		}
		if sev1.Total != 2 || len(sev1.Items) != 2 {
			t.Fatalf("expected 2 SEV-1 incidents, got %+v", sev1)
		}
		for _, it := range sev1.Items {
			if it.Severity != "SEV-1" {
				t.Fatalf("SEV-1 filter leaked %+v", it)
			}
		}

		all, err := repo.List(ctx, store.ListFilter{Severity: "UNKNOWN", Page: 1, PageSize: 999})
		if err != nil {
			t.Fatalf("List unknown severity: %v", err)
		}
		if all.Total != 6 || all.PageSize != store.MaxPageSize {
			t.Fatalf("expected normalized total=6 pageSize=%d, got %+v", store.MaxPageSize, all)
		}
	})

	t.Run("out_of_range_page_clamps", func(t *testing.T) {
		repo := newRepo(t)
		ctx := context.Background()

		clamped, err := repo.List(ctx, store.ListFilter{Severity: "all", Page: 99, PageSize: 4})
		if err != nil {
			t.Fatalf("List page 99: %v", err)
		}
		if clamped.TotalPages != 2 || clamped.Page != 2 || len(clamped.Items) != 2 {
			t.Fatalf("expected clamped page 2 of 2 with 2 items, got %+v", clamped)
		}
	})

	t.Run("context_cancellation_honored", func(t *testing.T) {
		repo := newRepo(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if _, err := repo.List(ctx, store.ListFilter{}); err == nil {
			t.Fatalf("expected List error on canceled context")
		}
		if _, err := repo.ListAudit(ctx, 5); err == nil {
			t.Fatalf("expected ListAudit error on canceled context")
		}
	})
}
