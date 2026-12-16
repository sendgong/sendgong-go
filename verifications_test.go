package sendgong

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

const verificationID = "0192f6c1-0000-7000-8000-0000000000c1"

const verificationJSON = `{"id":"0192f6c1-0000-7000-8000-0000000000c1","status":"pending","to":"+233•••••••01","country":"GH","channels":["sms"],"locale":"en","attempts":0,"attemptsLeft":5,"messageId":"0192f6c1-0000-7000-8000-0000000000d1","createdAt":"2026-12-14T09:00:00Z","expiresAt":"2026-12-14T09:10:00Z"`

func TestVerificationStartRetriesOnlyUnderAKey(t *testing.T) {
	var keys []string
	c, seen := recorder(t, func(n int, r *http.Request) (int, string) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		if n == 0 {
			return 503, `{"status":503}`
		}
		return 201, verificationJSON + `,"deduplicated":false}`
	})
	app := "Kente"
	v, err := c.Verifications.Start(context.Background(), StartVerificationBody{To: "+233200000001", AppName: &app}, WithIdempotencyKey("signup-1042"))
	if err != nil || v.Id != verificationID {
		t.Fatalf("got %+v %v", v, err)
	}
	if got := seen(); len(got) != 2 || got[0].Path != "/v1/verifications" || got[0].Body["to"] != "+233200000001" || keys[0] != "signup-1042" {
		t.Fatalf("requests %+v keys %v", got, keys)
	}

	once, seenOnce := recorder(t, func(int, *http.Request) (int, string) { return 503, `{"status":503}` })
	if _, err := once.Verifications.Start(context.Background(), StartVerificationBody{To: "+233200000001"}); err == nil || len(seenOnce()) != 1 {
		t.Fatalf("a start without a key is not retried: %v, %d requests", err, len(seenOnce()))
	}
}

func TestVerificationCheckIsNeverRetried(t *testing.T) {
	c, seen := recorder(t, func(int, *http.Request) (int, string) { return 503, `{"status":503}` })
	if _, err := c.Verifications.Check(context.Background(), verificationID, "123456"); err == nil || len(seen()) != 1 {
		t.Fatalf("check retried: %v, %d requests", err, len(seen()))
	}
	ok, seenOK := recorder(t, func(int, *http.Request) (int, string) {
		return 200, `{"id":"` + verificationID + `","status":"pending","valid":false,"reason":"incorrect","attemptsLeft":4}`
	})
	res, err := ok.Verifications.Check(context.Background(), verificationID, "000000")
	if err != nil || res.Valid || res.Reason != "incorrect" || res.AttemptsLeft != 4 {
		t.Fatalf("got %+v %v", res, err)
	}
	if got := seenOK(); got[0].Path != "/v1/verifications/"+verificationID+"/check" || got[0].Body["code"] != "000000" {
		t.Fatalf("request %+v", got[0])
	}
}

func TestVerificationCancelIsRetriedAndSettingsArePut(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 503, `{"status":503}`
		}
		return 200, verificationJSON + `}`
	})
	if _, err := c.Verifications.Cancel(context.Background(), verificationID); err != nil || len(seen()) != 2 {
		t.Fatalf("cancel: %v, %d requests", err, len(seen()))
	}
	s, seenS := recorder(t, func(int, *http.Request) (int, string) { return 200, `{"allowedCountries":["GH"]}` })
	if _, err := s.Verifications.UpdateSettings(context.Background(), VerifySettingsBody{AllowedCountries: &[]string{"GH", "NG"}}); err != nil {
		t.Fatal(err)
	}
	if got := seenS(); got[0].Method != http.MethodPut || got[0].Path != "/v1/verify-settings" {
		t.Fatalf("request %+v", got[0])
	}
	if _, err := s.Verifications.Get(context.Background(), ".."); err == nil {
		t.Fatal("a path id with a dot segment is refused before any request")
	}
}

func TestVerificationsIterateFollowsNextCursor(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 200, `{"items":[` + verificationJSON + `}],"nextCursor":"1797238800000000000.0192f6c1"}`
		}
		return 200, `{"items":[` + verificationJSON + `,"settledAt":"2026-12-14T09:01:12Z"}]}`
	})
	limit := int64(1)
	var ids []string
	for v, err := range c.Verifications.Iterate(context.Background(), &ListVerificationsParams{Limit: &limit}) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, v.Id)
	}
	got := seen()
	if len(ids) != 2 || ids[0] != verificationID || got[0].Method != http.MethodGet || got[0].Path != "/v1/verifications" {
		t.Fatalf("ids %v, requests %+v", ids, got)
	}
	if got[0].Query != "limit=1" || got[1].Query != "cursor=1797238800000000000.0192f6c1&limit=1" {
		t.Fatalf("queries %q %q", got[0].Query, got[1].Query)
	}
}

func TestVerificationsListWithoutTheScopeIsPermissionDenied(t *testing.T) {
	c, seen := recorder(t, func(int, *http.Request) (int, string) {
		return 403, `{"status":403,"title":"Forbidden","code":"forbidden","detail":"needs verify:manage"}`
	})
	if _, err := c.Verifications.List(context.Background(), nil); !errors.Is(err, ErrPermissionDenied) || len(seen()) != 1 {
		t.Fatalf("want ErrPermissionDenied once, got %v after %d requests", err, len(seen()))
	}
}
