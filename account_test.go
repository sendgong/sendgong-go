package sendgong

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestAccountReadsBalancesUsageAndTopsUpTestCredit(t *testing.T) {
	var calls atomic.Int32
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		seen = append(seen, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/account/balances":
			_, _ = w.Write([]byte(`{"items":[{"channel":"sms","currency":"GHS","postedMinorDecimal":"9940","heldMinorDecimal":"6","frozenMinorDecimal":"0","availableMinorDecimal":"9934","debtMinorDecimal":"0","blocked":false,"usage":[]}]}`))
		case "/v1/usage":
			_, _ = w.Write([]byte(`{"from":"2026-12-01","to":"2026-12-14","items":[]}`))
		case "/v1/account/test-credit":
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	c, err := New(testKey, WithBaseURL(srv.URL), WithMaxRetries(2))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	b, err := c.Account.Balances(ctx)
	if err != nil || b.Items == nil || len(*b.Items) != 1 || (*b.Items)[0].AvailableMinorDecimal != "9934" {
		t.Fatalf("balances %+v %v", b, err)
	}
	from, to := "2026-12-01", "2026-12-14"
	if _, err := c.Account.Usage(ctx, &GetUsageParams{From: &from, To: &to}); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	if _, err := c.Account.ResetTestCredit(ctx); err == nil {
		t.Fatal("a 503 top-up must fail")
	}
	if n := calls.Load() - before; n != 1 {
		t.Errorf("test credit top-up sent %d times: it must not be retried", n)
	}
	want := []string{"GET /v1/account/balances?", "GET /v1/usage?from=2026-12-01&to=2026-12-14", "POST /v1/account/test-credit?"}
	for i, w := range want {
		if i >= len(seen) || seen[i] != w {
			t.Errorf("call %d = %v, want %s", i, seen, w)
		}
	}
}
