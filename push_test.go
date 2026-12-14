package sendgong

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const deviceJSON = `{"id":"0193b2c0-6a10-7b44-9c2d-1e3f5a7b9c01","recipientRef":"cust_synthetic_1","provider":"fcm","platform":"android","tokenHint":"…456789","createdAt":"2026-12-14T09:00:00Z","lastSeenAt":"2026-12-14T09:00:00Z"}`

const fcmToken = "synthetic-fcm-registration-token-0123456789abcdef"

func TestPushDeviceRegisterIsRetriedAndListedByRef(t *testing.T) {
	c, seen := recorder(t, func(n int, r *http.Request) (int, string) {
		switch {
		case n == 0:
			return 503, `{"status":503}`
		case r.Method == http.MethodGet:
			return 200, `{"data":[` + deviceJSON + `]}`
		case r.Method == http.MethodDelete || strings.HasSuffix(r.URL.Path, "/unregister"):
			return 204, ``
		}
		return 201, deviceJSON
	})
	ctx := context.Background()
	d, err := c.PushDevices.Register(ctx, RegisterPushDeviceBody{RecipientRef: "cust_synthetic_1", Provider: RegisterPushDeviceBodyProviderFcm, Platform: RegisterPushDeviceBodyPlatformAndroid, Token: fcmToken})
	if err != nil || d.TokenHint != "…456789" {
		t.Fatalf("register: %+v %v", d, err)
	}
	list, err := c.PushDevices.List(ctx, "cust synthetic/1")
	if err != nil || list.Data == nil || len(*list.Data) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if err := c.PushDevices.Delete(ctx, d.Id); err != nil {
		t.Fatal(err)
	}
	if err := c.PushDevices.Unregister(ctx, UnregisterPushDeviceBody{Provider: UnregisterPushDeviceBodyProviderApns, Token: fcmToken}); err != nil {
		t.Fatal(err)
	}
	got := seen()
	want := [][2]string{{"POST", "/v1/push/devices"}, {"POST", "/v1/push/devices"}, {"GET", "/v1/push/devices"}, {"DELETE", "/v1/push/devices/" + d.Id}, {"POST", "/v1/push/devices/unregister"}}
	if len(got) != len(want) {
		t.Fatalf("requests %+v", got)
	}
	for i, w := range want {
		if got[i].Method != w[0] || got[i].Path != w[1] {
			t.Errorf("request %d: %s %s, want %v", i, got[i].Method, got[i].Path, w)
		}
	}
	if got[0].Body["token"] != fcmToken || got[2].Query != "recipientRef=cust+synthetic%2F1" || got[4].Body["provider"] != "apns" {
		t.Fatalf("bodies %+v", got)
	}
	if _, err := c.PushDevices.List(ctx, " "); err == nil {
		t.Fatal("an empty recipientRef is refused before any request")
	}
}

func TestPushChannelGateIsAValidationErrorWithItsCode(t *testing.T) {
	c, _ := recorder(t, func(int, *http.Request) (int, string) {
		return 422, `{"status":422,"code":"channel_unavailable","detail":"push is not enabled"}`
	})
	_, err := c.PushDevices.Register(context.Background(), RegisterPushDeviceBody{RecipientRef: "c", Provider: RegisterPushDeviceBodyProviderFcm, Platform: RegisterPushDeviceBodyPlatformWeb, Token: fcmToken})
	var api *APIError
	if !errors.Is(err, ErrValidation) || !errors.As(err, &api) || api.Code != "channel_unavailable" {
		t.Fatalf("got %v", err)
	}
}

func TestPushCredentials(t *testing.T) {
	view := `{"provider":"fcm","version":2,"status":"active","hint":{"projectId":"synthetic-project"},"updatedAt":"2026-12-14T09:00:00Z"}`
	c, seen := recorder(t, func(_ int, r *http.Request) (int, string) {
		switch r.Method {
		case http.MethodGet:
			return 200, `{"source":"tenant","allowSensitive":false,"credentials":[` + view + `]}`
		case http.MethodDelete:
			return 204, ``
		}
		return 200, view
	})
	ctx := context.Background()
	got, err := c.PushCredentials.Get(ctx)
	if err != nil || got.Source != Tenant {
		t.Fatalf("get: %+v %v", got, err)
	}
	sa := `{"type":"service_account","project_id":"synthetic-project"}`
	if v, err := c.PushCredentials.SetFCM(ctx, sa); err != nil || v.Version != 2 {
		t.Fatalf("fcm: %+v %v", v, err)
	}
	// A placeholder, not a key: the API checks the PEM.
	if _, err := c.PushCredentials.SetAPNs(ctx, PutAPNsCredentialBody{KeyId: "ABCDEFGHIJ", TeamId: "TEAM000000", BundleId: "com.example.synthetic", Environment: Sandbox, PrivateKey: "synthetic-p8-placeholder"}); err != nil {
		t.Fatal(err)
	}
	if err := c.PushCredentials.Delete(ctx, DeletePushCredentialsParamsProviderFcm); err != nil {
		t.Fatal(err)
	}
	s := seen()
	if s[1].Method != http.MethodPut || s[1].Path != "/v1/push/credentials/fcm" || s[1].Body["serviceAccountJson"] != sa {
		t.Fatalf("fcm request %+v", s[1])
	}
	if s[2].Path != "/v1/push/credentials/apns" || s[2].Body["environment"] != "sandbox" || s[2].Body["keyId"] != "ABCDEFGHIJ" {
		t.Fatalf("apns request %+v", s[2])
	}
	if s[3].Method != http.MethodDelete || s[3].Path != "/v1/push/credentials/fcm" {
		t.Fatalf("delete request %+v", s[3])
	}
}

func TestPushSettings(t *testing.T) {
	c, seen := recorder(t, func(n int, r *http.Request) (int, string) {
		switch n {
		case 0:
			return 200, `{"source":"tenant","credentials":[],"allowSensitive":true}`
		case 1:
			return 503, `{"status":503}`
		}
		return 200, `{"source":"tenant","credentials":[],"allowSensitive":false}`
	})
	ctx := context.Background()
	got, err := c.PushCredentials.SetSettings(ctx, PushSettingsBody{AllowSensitive: true})
	if err != nil || !got.AllowSensitive {
		t.Fatalf("on: %+v %v", got, err)
	}
	// A PUT is retried: the 503 is followed by a second try.
	got, err = c.PushCredentials.SetSettings(ctx, PushSettingsBody{AllowSensitive: false})
	if err != nil || got.AllowSensitive {
		t.Fatalf("off: %+v %v", got, err)
	}
	s := seen()
	if len(s) != 3 {
		t.Fatalf("requests %+v", s)
	}
	for i, want := range []bool{true, false, false} {
		if s[i].Method != http.MethodPut || s[i].Path != "/v1/push/settings" || s[i].Body["allowSensitive"] != want {
			t.Fatalf("request %d: %+v", i, s[i])
		}
	}
}

func TestPushSettingsMissingScope(t *testing.T) {
	c, _ := recorder(t, func(int, *http.Request) (int, string) {
		return 403, `{"status":403,"code":"insufficient_scope"}`
	})
	_, err := c.PushCredentials.SetSettings(context.Background(), PushSettingsBody{AllowSensitive: true})
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("got %v", err)
	}
}

func TestMintInAppTokenUsesTheAPIKeyAndIsRetried(t *testing.T) {
	var auth []string
	c, seen := recorder(t, func(n int, r *http.Request) (int, string) {
		auth = append(auth, r.Header.Get("Authorization"))
		if n == 0 {
			return 502, `{}`
		}
		return 201, `{"token":"sgit_synthetic","recipientRef":"cust_synthetic_1","expiresAt":"2026-12-14T10:00:00Z"}`
	})
	ttl := int64(600)
	tok, err := c.InApp.MintToken(context.Background(), MintInAppTokenBody{RecipientRef: "cust_synthetic_1", TtlSeconds: &ttl})
	if err != nil || tok.Token != "sgit_synthetic" {
		t.Fatalf("got %+v %v", tok, err)
	}
	if got := seen(); len(got) != 2 || got[0].Path != "/v1/inapp/tokens" || got[0].Body["ttlSeconds"] != float64(600) || auth[0] != "Bearer "+testKey {
		t.Fatalf("requests %+v auth %v", got, auth)
	}
	var cfg *ConfigurationError
	if _, err := New("sgit_synthetic"); !errors.As(err, &cfg) {
		t.Fatalf("a subscriber token as an API key: %v", err)
	}
}

// subscriberServer answers the feed routes and records each request's path and bearer.
func subscriberServer(t *testing.T, answer func(r *http.Request) (int, string)) (*Subscriber, func() [][2]string) {
	t.Helper()
	var mu sync.Mutex
	var seen [][2]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, [2]string{r.Method + " " + r.URL.RequestURI(), r.Header.Get("Authorization")})
		mu.Unlock()
		status, body := answer(r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	s, err := NewSubscriber("sgit_synthetic", WithBaseURL(srv.URL), noWait())
	if err != nil {
		t.Fatal(err)
	}
	return s, func() [][2]string { mu.Lock(); defer mu.Unlock(); return append([][2]string(nil), seen...) }
}

const itemJSON = `{"id":"0193b2c0-7b20-7c55-8d3e-2f4a6b8c0d12","messageId":"0193b2c0-5d1f-7e02-9a6b-4c8d1f3e5a27","category":"utility","title":"Order shipped","body":"Your order is on its way.","createdAt":"2026-12-14T09:00:00Z","read":true,"readAt":"2026-12-14T09:05:00Z"}`

func TestSubscriberSendsTheTokenAndReadsTheFeed(t *testing.T) {
	s, seen := subscriberServer(t, func(r *http.Request) (int, string) {
		switch r.URL.Path {
		case "/v1/inapp/feed":
			return 200, `{"data":[` + itemJSON + `],"nextCursor":"c2","unreadCount":1}`
		case "/v1/inapp/feed/unread-count":
			return 200, `{"unreadCount":4}`
		case "/v1/inapp/feed/read-all":
			return 200, `{"marked":4,"more":false}`
		}
		return 200, itemJSON
	})
	ctx := context.Background()
	limit, unread := int64(10), true
	page, err := s.Feed(ctx, &GetInappFeedParams{Limit: &limit, Unread: &unread})
	if err != nil || page.UnreadCount != 1 || page.NextCursor == nil || *page.NextCursor != "c2" || len(*page.Data) != 1 {
		t.Fatalf("feed: %+v %v", page, err)
	}
	if n, err := s.UnreadCount(ctx); err != nil || n.UnreadCount != 4 {
		t.Fatalf("count: %+v %v", n, err)
	}
	id := "0193b2c0-7b20-7c55-8d3e-2f4a6b8c0d12"
	if it, err := s.MarkRead(ctx, id); err != nil || !it.Read {
		t.Fatalf("read: %+v %v", it, err)
	}
	if _, err := s.MarkUnread(ctx, id); err != nil {
		t.Fatal(err)
	}
	if all, err := s.MarkAllRead(ctx); err != nil || all.Marked != 4 {
		t.Fatalf("read-all: %+v %v", all, err)
	}
	want := []string{"GET /v1/inapp/feed?limit=10&unread=true", "GET /v1/inapp/feed/unread-count", "POST /v1/inapp/feed/" + id + "/read", "POST /v1/inapp/feed/" + id + "/unread", "POST /v1/inapp/feed/read-all"}
	got := seen()
	for i, w := range want {
		if got[i][0] != w || got[i][1] != "Bearer sgit_synthetic" {
			t.Errorf("request %d: %v, want %s with the subscriber token", i, got[i], w)
		}
	}
	if _, err := s.MarkRead(ctx, ".."); err == nil {
		t.Fatal("a dot segment is refused before any request")
	}
}

func TestSubscriberErrorsAreTyped(t *testing.T) {
	s, seen := subscriberServer(t, func(r *http.Request) (int, string) {
		if strings.HasSuffix(r.URL.Path, "/read") {
			return 404, `{"status":404,"title":"Not Found"}`
		}
		return 401, `{"status":401,"title":"Unauthorized"}`
	})
	if _, err := s.MarkRead(context.Background(), "0193b2c0-0000-7000-8000-000000000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another contact's item: %v", err)
	}
	if _, err := s.UnreadCount(context.Background()); !errors.Is(err, ErrAuthentication) {
		t.Fatalf("an expired token: %v", err)
	}
	if len(seen()) != 2 {
		t.Fatalf("a 401 or 404 is not retried: %d requests", len(seen()))
	}
}

func TestNewSubscriberRefusesAnAPIKey(t *testing.T) {
	var cfg *ConfigurationError
	for _, bad := range []string{"", testKey, "sg_live_synthetic", "nm_live_synthetic", "not-a-token"} {
		if _, err := NewSubscriber(bad); !errors.As(err, &cfg) {
			t.Errorf("%q: want a ConfigurationError, got %v", bad, err)
		}
	}
}
