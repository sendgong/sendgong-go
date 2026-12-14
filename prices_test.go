package sendgong

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAccountPricesReadsThePriceList(t *testing.T) {
	var path, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, method = r.URL.Path, r.Method
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"channel":"whatsapp","category":"utility","prefix":"","unit":"message","unitPriceMinor":5,"currency":"GHS"}]}`))
	}))
	defer srv.Close()
	c, err := New(testKey, WithBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.Account.Prices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if method != http.MethodGet || path != "/v1/account/prices" {
		t.Errorf("%s %s", method, path)
	}
	if out.Items == nil || len(*out.Items) != 1 {
		t.Fatalf("decoded %+v", out.Items)
	}
	if p := (*out.Items)[0]; p.UnitPriceMinor != 5 || p.Category == nil || *p.Category != "utility" {
		t.Errorf("decoded %+v", p)
	}
}
