package store_test

import (
	"net/http/httptest"
	"testing"

	"github.com/MegacoderKim/pulse/examples/incident-console/store"
	"github.com/MegacoderKim/pulse/examples/incident-console/store/storetest"
)

func TestRepositoryContractAcrossMemoryAndHTTP(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		storetest.RunReadOnlyContract(t, func(t *testing.T) store.Repository {
			return store.NewMemoryStore()
		})
	})

	t.Run("http_json", func(t *testing.T) {
		storetest.RunReadOnlyContract(t, func(t *testing.T) store.Repository {
			srv := httptest.NewServer(store.NewIncidentAPIHandler(store.NewMemoryStore()))
			t.Cleanup(srv.Close)
			hs, err := store.NewHTTPStore(store.HTTPStoreConfig{
				BaseURL: srv.URL,
				Client:  srv.Client(),
			})
			if err != nil {
				t.Fatalf("NewHTTPStore: %v", err)
			}
			return hs
		})
	})
}
