package sendgong

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testKey = "sg_test_unit_synthetic"

func noWait() Option {
	return withClock(func() float64 { return 0.5 }, func(context.Context, time.Duration) error { return nil })
}

func TestNewRefusesUnsafeConfiguration(t *testing.T) {
	var cfg *ConfigurationError
	for name, try := range map[string]func() (*Client, error){
		"empty key":         func() (*Client, error) { return New(" ") },
		"plain http remote": func() (*Client, error) { return New(testKey, WithBaseURL("http://api.example.test")) },
		"not a url":         func() (*Client, error) { return New(testKey, WithBaseURL("::")) },
		"bad version":       func() (*Client, error) { return New(testKey, WithAPIVersion("latest")) },
		"negative retries":  func() (*Client, error) { return New(testKey, WithMaxRetries(-1)) },
		"nil http client":   func() (*Client, error) { return New(testKey, WithHTTPClient(nil)) },
	} {
		if _, err := try(); !errors.As(err, &cfg) {
			t.Errorf("%s: want a ConfigurationError, got %v", name, err)
		}
	}
	for _, ok := range []string{"http://localhost:8080", "http://127.0.0.1:1", "https://api.example.test/base"} {
		if _, err := New(testKey, WithBaseURL(ok)); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	if _, err := New(testKey, WithBaseURL("http://sendgong.internal"), WithInsecureHTTP()); err != nil {
		t.Errorf("insecure opt-in: %v", err)
	}
}

func TestPathEncodesAndRefusesDotSegments(t *testing.T) {
	p, err := Path("/v1/outbound-messages/{id}/cancel", "a/b c")
	if err != nil || p != "/v1/outbound-messages/a%2Fb%20c/cancel" {
		t.Fatalf("got %q %v", p, err)
	}
	for _, bad := range [][]string{{""}, {"."}, {".."}, {}, {"a", "b"}} {
		if _, err := Path("/v1/x/{id}", bad...); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
	c, _ := New(testKey, WithBaseURL("http://localhost"))
	if _, err := c.Messages.Get(context.Background(), ".."); err == nil {
		t.Error("Get(..) sent a request")
	}
}

func TestBackoff(t *testing.T) {
	if d := backoff(3, 2*time.Second, true, func() float64 { return 1 }); d != 2*time.Second {
		t.Errorf("Retry-After not honoured: %v", d)
	}
	if d := backoff(0, time.Hour, true, func() float64 { return 1 }); d != maxRetryAfter {
		t.Errorf("Retry-After not capped: %v", d)
	}
	for attempt, want := range []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second} {
		if d := backoff(attempt, 0, false, func() float64 { return 1 }); d != want {
			t.Errorf("attempt %d: %v, want %v", attempt, d, want)
		}
	}
	if d := backoff(40, 0, false, func() float64 { return 0.25 }); d != 2*time.Second {
		t.Errorf("full jitter: %v", d)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Duration{"0": 0, "3": 3 * time.Second, "1.5": 1500 * time.Millisecond, now.Add(10 * time.Second).Format(http.TimeFormat): 10 * time.Second} {
		if d, ok := parseRetryAfter(in, now); !ok || d != want {
			t.Errorf("%q: %v %v, want %v", in, d, ok, want)
		}
	}
	for _, bad := range []string{"", "soon", "-1"} {
		if _, ok := parseRetryAfter(bad, now); ok {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestErrorsMatchTheirKind(t *testing.T) {
	for status, want := range map[int]error{400: ErrValidation, 401: ErrAuthentication, 402: ErrInsufficientBalance, 403: ErrPermissionDenied, 404: ErrNotFound, 409: ErrConflict, 422: ErrValidation, 429: ErrRateLimit, 503: ErrServer} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("X-Request-Id", "req_synthetic")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"title":"t","detail":"synthetic","code":"c_` + strconv.Itoa(status) + `"}`))
		}))
		c, _ := New(testKey, WithBaseURL(srv.URL), WithMaxRetries(0))
		_, err := c.Account.Get(context.Background())
		srv.Close()
		var api *APIError
		if !errors.Is(err, want) || !errors.As(err, &api) || api.RequestID != "req_synthetic" || api.Code != "c_"+strconv.Itoa(status) {
			t.Errorf("%d: %v", status, err)
		}
		if errors.Is(err, ErrConflict) && status != 409 {
			t.Errorf("%d matched ErrConflict", status)
		}
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Store(true)
		}
	}))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL+"/steal", http.StatusFound))
	defer srv.Close()
	c, _ := New(testKey, WithBaseURL(srv.URL))
	_, err := c.Account.Get(context.Background())
	var api *APIError
	if !errors.As(err, &api) || api.StatusCode != http.StatusFound || leaked.Load() {
		t.Fatalf("redirect: %v leaked=%v", err, leaked.Load())
	}
}

func TestConnectionErrorsRetryOnlyIdempotentCalls(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		hj, _ := w.(http.Hijacker)
		conn, _, _ := hj.Hijack()
		_ = conn.Close()
	}))
	defer srv.Close()
	c, _ := New(testKey, WithBaseURL(srv.URL), WithMaxRetries(2), noWait())
	var conn *ConnectionError
	if _, err := c.Account.Get(context.Background()); !errors.As(err, &conn) || calls.Load() != 3 {
		t.Fatalf("GET: %v after %d calls", err, calls.Load())
	}
	calls.Store(0)
	if _, err := c.WebhookEndpoints.Create(context.Background(), WebhookEndpointCreate{Url: "https://hooks.example.test"}); !errors.As(err, &conn) || calls.Load() != 1 {
		t.Fatalf("POST: %v after %d calls", err, calls.Load())
	}
}

func TestTimeoutIsPerTryAndTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	c, _ := New(testKey, WithBaseURL(srv.URL), WithTimeout(20*time.Millisecond), WithMaxRetries(0))
	var conn *ConnectionError
	if _, err := c.Account.Get(context.Background()); !errors.As(err, &conn) || !conn.Timeout {
		t.Fatalf("want a timeout, got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Account.Get(ctx); !errors.Is(err, context.Canceled) || !errors.As(err, &conn) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestTelemetryNeverSeesTheKeyAndCannotBreakACall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"Synthetic"}`))
	}))
	defer srv.Close()
	var seen []RequestEvent
	c, _ := New(testKey, WithBaseURL(srv.URL), WithOnRequest(func(e RequestEvent) {
		seen = append(seen, e)
		panic("telemetry bug")
	}))
	got, err := c.Account.Get(context.Background())
	if err != nil || got.Name != "Synthetic" {
		t.Fatalf("%v %v", got, err)
	}
	if len(seen) != 1 || seen[0].Status != 200 || seen[0].Path != "/v1/account" || strings.Contains(seen[0].Path+seen[0].Method, testKey) {
		t.Fatalf("events %+v", seen)
	}
}

func TestQueryEncodingAndHeaders(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()
	c, _ := New(testKey, WithBaseURL(srv.URL+"/base/"), WithUserAgent("acme/1"), WithHeader("X-Trace", "t1"))
	st := ListOutboundMessagesParamsStatus("delivered")
	if _, err := c.Messages.List(context.Background(), &ListOutboundMessagesParams{Status: &st, Limit: Ptr[int64](5)}, WithCallHeader("X-Call", "c1")); err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/base/v1/outbound-messages" || got.URL.Query().Encode() != (url.Values{"status": {"delivered"}, "limit": {"5"}}).Encode() {
		t.Fatalf("url %s", got.URL)
	}
	if got.Header.Get("Authorization") != "Bearer "+testKey || !strings.HasPrefix(got.Header.Get("User-Agent"), "acme/1 sendgong-go/") ||
		got.Header.Get("X-Trace") != "t1" || got.Header.Get("X-Call") != "c1" || got.Header.Get("Sendgong-Version") != "" {
		t.Fatalf("headers %v", got.Header)
	}
	if _, err := encodeQuery(42); err == nil {
		t.Fatal("a non-struct query was accepted")
	}
}

func TestEmailSendNeedsAnIdempotencyKeyAndRetries(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") != "inv-1" {
			t.Errorf("key %q", r.Header.Get("Idempotency-Key"))
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"batchId":"b1"}`))
	}))
	defer srv.Close()
	c, _ := New(testKey, WithBaseURL(srv.URL), noWait())
	if _, err := c.Email.Send(context.Background(), SendEmailBody{}, ""); err == nil {
		t.Fatal("sent without a key")
	}
	if _, err := c.Email.Send(context.Background(), SendEmailBody{}, "inv-1"); err != nil || calls.Load() != 2 {
		t.Fatalf("%v after %d", err, calls.Load())
	}
}

func TestIterateStopsFetchingWhenTheLoopBreaks(t *testing.T) {
	var pages atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		_, _ = w.Write([]byte(`{"items":[{"id":"m1"},{"id":"m2"}],"nextCursor":"m2"}`))
	}))
	defer srv.Close()
	c, _ := New(testKey, WithBaseURL(srv.URL))
	for m, err := range c.Messages.Iterate(context.Background(), nil) {
		if err != nil || m.Id != "m1" {
			t.Fatalf("%v %v", m.Id, err)
		}
		break
	}
	if pages.Load() != 1 {
		t.Fatalf("%d pages fetched", pages.Load())
	}
}

func TestMessagesIterateSendsCursorAndFollowsNextCursor(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 200, `{"items":[{"id":"m1"}],"nextCursor":"cur-2"}`
		}
		return 200, `{"items":[{"id":"m2"}]}`
	})
	status := ListOutboundMessagesParamsStatus("delivered")
	var ids []string
	for m, err := range c.Messages.Iterate(context.Background(), &ListOutboundMessagesParams{Status: &status}) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.Id)
	}
	got := seen()
	if fmt.Sprint(ids) != "[m1 m2]" || len(got) != 2 || got[0].Query != "status=delivered" || got[1].Query != "cursor=cur-2&status=delivered" {
		t.Fatalf("ids %v, requests %+v", ids, got)
	}
}

func TestWebhookEventsReadsNextCursor(t *testing.T) {
	c, seen := recorder(t, func(int, *http.Request) (int, string) {
		return 200, `{"items":[{"id":"e2","type":"t","payload":{}}],"nextCursor":"e2"}`
	})
	cursor := "e1"
	page, err := c.Webhook.Events(context.Background(), &ListWebhookEventsParams{Cursor: &cursor})
	if err != nil || page.NextCursor == nil || *page.NextCursor != "e2" || page.NextAfter != nil || seen()[0].Query != "cursor=e1" {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestRequestLogsPagesBackWithCursor(t *testing.T) {
	c, seen := recorder(t, func(int, *http.Request) (int, string) {
		return 200, `{"items":[],"nextCursor":"c0"}`
	})
	cursor := "c1"
	page, err := c.RequestLogs.List(context.Background(), &ListRequestLogsParams{Cursor: &cursor})
	if err != nil || page.NextCursor == nil || *page.NextCursor != "c0" || seen()[0].Query != "cursor=c1" {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestUnreadableSuccessIsADecodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>")) }))
	defer srv.Close()
	c, _ := New(testKey, WithBaseURL(srv.URL))
	var dec *DecodeError
	if _, err := c.Account.Get(context.Background()); !errors.As(err, &dec) || dec.StatusCode != 200 {
		t.Fatalf("%v", err)
	}
}

func TestEventPayloadIsKeptRaw(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"id":"e1","type":"t","payload":{"z":1,"a":12345678901234567890}}]}`))
	}))
	defer srv.Close()
	c, _ := New(testKey, WithBaseURL(srv.URL))
	page, err := c.Webhook.Events(context.Background(), nil)
	if err != nil || len(page.Items) != 1 || string(page.Items[0].Payload) != `{"z":1,"a":12345678901234567890}` {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestRequestLogsTail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/request-logs" || r.URL.Query().Get("after") != "c1" || r.URL.Query().Get("status") != "errors" {
			t.Errorf("request: %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"items":[{"id":"c2","at":"2026-12-12T09:00:00Z","method":"POST","route":"/v1/outbound-messages","operation":"send-outbound-message","status":422,"latencyMs":3.5,"keyId":"k1"}],"nextAfter":"c2"}`))
	}))
	defer srv.Close()
	c, _ := New(testKey, WithBaseURL(srv.URL))
	after, status := "c1", ListRequestLogsParamsStatus("errors")
	page, err := c.RequestLogs.List(context.Background(), &ListRequestLogsParams{After: &after, Status: &status})
	if err != nil || page.Items == nil || len(*page.Items) != 1 || (*page.Items)[0].Status != 422 || *page.NextAfter != "c2" {
		t.Fatalf("%+v %v", page, err)
	}
}

func sign(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func TestVerifyWebhookLegacyBody(t *testing.T) {
	body := []byte(`{"messageId":"m1","status":"delivered","timestamp":"2026-12-12T12:00:00Z"}`)
	now := time.Unix(1765540800, 0)
	ts := strconv.FormatInt(now.Unix(), 10)
	h := http.Header{"X-Webhook-Timestamp": {ts}, "X-Webhook-Signature": {sign("whsec_unit", ts, body)}, "X-Webhook-Id": {"evt_1"}, "X-Webhook-Event": {"message.status"}}
	got, err := VerifyWebhook(body, h, "whsec_unit", WithNow(now))
	if err != nil || got.Event.Type != "message.status" || string(got.Event.Data) != string(body) || got.Attempt != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := VerifyWebhook(body, h, ""); !errors.Is(err, ErrWebhookVerification) {
		t.Fatalf("empty secret: %v", err)
	}
}
