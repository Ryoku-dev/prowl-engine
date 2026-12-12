package research

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/neur0map/prowl/internal/netpolicy"
)

func TestBraveKeyNeverBecomesAQueryOrRetainedResult(t *testing.T) {
	const key = "fixture-private-credential-without-vendor-prefix"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"web":{"results":[{"url":"https://example.org/result","title":"public title","description":%q}]}}`, key)
	}))
	defer server.Close()
	provider, err := NewBrave(BraveOptions{APIKey: key, Endpoint: server.URL + "/search", Network: netpolicy.Policy{AllowPrivate: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = provider.Search(context.Background(), ProviderQuery{Explicit: true, Query: "public " + key}); !errors.Is(err, ErrSecret) {
		t.Fatalf("configured key became a search query: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("secret query reached provider")
	}
	if _, err = provider.Search(context.Background(), ProviderQuery{Explicit: true, Query: "public documentation"}); !errors.Is(err, ErrProvider) {
		t.Fatalf("provider credential echo became result data: %v", err)
	}
	if strings.Contains(err.Error(), key) {
		t.Fatal("credential disclosed by error")
	}
	if calls.Load() != 1 {
		t.Fatal("unexpected provider retry")
	}
}
