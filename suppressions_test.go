package sendgong

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
)

const suppressionJSON = `{"channel":"sms","address":"+233•••••••01","masked":true,"source":"api","createdAt":"2026-12-15T09:00:00Z"}`

func TestSuppressionsAddAndRemoveAreRetriedAndReportRefusals(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 503, `{"status":503}`
		}
		return 200, `{"changed":1,"unchanged":1,"refused":[{"index":2,"reason":"invalid_address"}]}`
	})
	ctx := context.Background()
	addresses := []string{"+233200000001", "0200000001", "not-a-number"}
	r, err := c.Suppressions.Add(ctx, SuppressionsBodyChannelSms, addresses)
	if err != nil || r.Changed != 1 || r.Unchanged != 1 {
		t.Fatalf("add: %+v %v", r, err)
	}
	if r.Refused == nil || len(*r.Refused) != 1 || (*r.Refused)[0].Index != 2 || (*r.Refused)[0].Reason != InvalidAddress {
		t.Fatalf("refused: %+v", r.Refused)
	}
	if _, err := c.Suppressions.Remove(ctx, SuppressionsBodyChannelEmail, []string{"ama@example.test"}); err != nil {
		t.Fatal(err)
	}
	got := seen()
	want := []string{"POST /v1/suppressions", "POST /v1/suppressions", "POST /v1/suppressions/remove"}
	if len(got) != len(want) {
		t.Fatalf("%d requests, want %d (the 503 is retried)", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Method+" "+got[i].Path != w {
			t.Errorf("request %d: %s %s, want %s", i, got[i].Method, got[i].Path, w)
		}
	}
	if got[0].Body["channel"] != "sms" || len(got[0].Body["addresses"].([]any)) != 3 {
		t.Errorf("add body: %v", got[0].Body)
	}
	if got[2].Body["channel"] != "email" || fmt.Sprint(got[2].Body["addresses"]) != "[ama@example.test]" {
		t.Errorf("remove body: %v", got[2].Body)
	}
}

func TestSuppressionsIterateFollowsTheOpaqueCursor(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 200, `{"items":[` + suppressionJSON + `,` + suppressionJSON + `],"nextCursor":"1797325200000000000.4f6c"}`
		}
		return 200, `{"items":[` + suppressionJSON + `]}`
	})
	limit := int64(2)
	var channels []SuppressionViewChannel
	for s, err := range c.Suppressions.Iterate(context.Background(), &ListSuppressionsParams{Limit: &limit}) {
		if err != nil {
			t.Fatal(err)
		}
		channels = append(channels, s.Channel)
	}
	got := seen()
	if len(channels) != 3 || got[0].Path != "/v1/suppressions" || got[0].Query != "limit=2" || got[1].Query != "cursor=1797325200000000000.4f6c&limit=2" {
		t.Fatalf("items %v, queries %q %q", channels, got[0].Query, got[1].Query)
	}
}

func TestSuppressionsListRefusalsAreTypedErrors(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 422, `{"status":422,"title":"Unprocessable Entity","code":"validation_failed","errors":[{"location":"query.cursor","message":"not a cursor"}]}`
		}
		return 403, `{"status":403,"title":"Forbidden","code":"forbidden","detail":"needs contacts:read"}`
	})
	bad := "not-a-cursor"
	_, err := c.Suppressions.List(context.Background(), &ListSuppressionsParams{Cursor: &bad})
	var api *APIError
	if !errors.Is(err, ErrValidation) || !errors.As(err, &api) || !slices.Contains(api.Fields(), "query.cursor") {
		t.Fatalf("a bad cursor: want a validation error on query.cursor, got %v", err)
	}
	for _, err := range c.Suppressions.Iterate(context.Background(), nil) {
		if !errors.Is(err, ErrPermissionDenied) {
			t.Fatalf("want ErrPermissionDenied, got %v", err)
		}
	}
	if n := len(seen()); n != 2 {
		t.Fatalf("%d requests: a 422 or 403 is not retried", n)
	}
}
