package sendgong

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type seenRequest struct {
	Method, Path, Query string
	Body                map[string]any
}

// recorder answers every request with answer and keeps what it was sent.
func recorder(t *testing.T, answer func(n int, r *http.Request) (int, string)) (*Client, func() []seenRequest) {
	t.Helper()
	var mu sync.Mutex
	var seen []seenRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		n := len(seen)
		seen = append(seen, seenRequest{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, body})
		mu.Unlock()
		status, out := answer(n, r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(srv.Close)
	c, err := New(testKey, WithBaseURL(srv.URL), noWait())
	if err != nil {
		t.Fatal(err)
	}
	return c, func() []seenRequest { mu.Lock(); defer mu.Unlock(); return append([]seenRequest(nil), seen...) }
}

func phones(n int) []RecipientRowBody {
	rows := make([]RecipientRowBody, n)
	for i := range rows {
		p := fmt.Sprintf("02400%05d", i)
		rows[i] = RecipientRowBody{Phone: &p}
	}
	return rows
}

func TestUploadListSendsPartsOf2000Rows(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		total := min((n+1)*ListPartRows, 4500)
		return 200, fmt.Sprintf(`{"id":"l1","region":"GH","total":%d,"columns":[],"expiresAt":"2026-12-14T09:00:00Z"}`, total)
	})
	list, err := c.Broadcasts.UploadList(context.Background(), "GH", phones(4500))
	if err != nil || list.Total != 4500 {
		t.Fatalf("got %+v %v", list, err)
	}
	want := [][2]any{{"/v1/recipient-lists", 2000}, {"/v1/recipient-lists/l1/rows", 2000}, {"/v1/recipient-lists/l1/rows", 500}}
	got := seen()
	if len(got) != len(want) {
		t.Fatalf("%d requests, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Path != w[0] || len(got[i].Body["rows"].([]any)) != w[1] {
			t.Errorf("request %d: %s with %d rows, want %v", i, got[i].Path, len(got[i].Body["rows"].([]any)), w)
		}
	}
	if got[0].Body["region"] != "GH" {
		t.Errorf("region: %v", got[0].Body["region"])
	}
}

func TestUploadListRefusesEmptyAndOversizedListsBeforeAnyRequest(t *testing.T) {
	c, seen := recorder(t, func(int, *http.Request) (int, string) { return 200, "{}" })
	var cfg *ConfigurationError
	for _, n := range []int{0, MaxListRows + 1} {
		if _, err := c.Broadcasts.UploadList(context.Background(), "GH", phones(n)); !errors.As(err, &cfg) {
			t.Errorf("%d rows: want a ConfigurationError, got %v", n, err)
		}
	}
	if len(seen()) != 0 {
		t.Fatalf("sent %d requests", len(seen()))
	}
}

func TestUploadListPartsAreNotRetried(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 200, `{"id":"l1","region":"GH","total":2000,"columns":[],"expiresAt":"2026-12-14T09:00:00Z"}`
		}
		return 503, `{"title":"unavailable"}`
	})
	if _, err := c.Broadcasts.UploadList(context.Background(), "GH", phones(2001)); !errors.Is(err, ErrServer) {
		t.Fatalf("want ErrServer, got %v", err)
	}
	if n := len(seen()); n != 2 {
		t.Fatalf("%d requests: a part was retried", n)
	}
}

func TestCreateBroadcastNeedsAClientRefAndIsRetried(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 503, `{"title":"unavailable"}`
		}
		return 202, `{"id":"b1","status":"queued"}`
	})
	list := "l1"
	text := "Hi {{first_name|there}}"
	in := StartBroadcastBody{Source: BroadcastSourceBody{List: &list}, Category: "marketing", Content: Content{Sms: &SMSContent{SenderId: "Test", Text: &text}}}
	var cfg *ConfigurationError
	if _, err := c.Broadcasts.Create(context.Background(), in); !errors.As(err, &cfg) || len(seen()) != 0 {
		t.Fatalf("no clientRef: %v, %d requests", err, len(seen()))
	}
	in.ClientRef = "spring-1"
	b, err := c.Broadcasts.Create(context.Background(), in)
	if err != nil || b.Id != "b1" {
		t.Fatalf("got %+v %v", b, err)
	}
	got := seen()
	if len(got) != 2 || got[1].Path != "/v1/broadcasts" || got[1].Body["clientRef"] != "spring-1" {
		t.Fatalf("requests: %+v", got)
	}
}

func TestCancelIsRetriedAndResumeIsNot(t *testing.T) {
	c, seen := recorder(t, func(int, *http.Request) (int, string) { return 503, `{"title":"unavailable"}` })
	_, _ = c.Broadcasts.Cancel(context.Background(), "b 1")
	cancels := len(seen())
	_, _ = c.Broadcasts.Resume(context.Background(), "b1")
	got := seen()
	if cancels != 3 || len(got) != 4 {
		t.Fatalf("cancel tried %d times (want 3), resume %d (want 1)", cancels, len(got)-cancels)
	}
	if got[0].Path != "/v1/broadcasts/b%201/cancel" || got[3].Path != "/v1/broadcasts/b1/resume" {
		t.Fatalf("paths: %s, %s", got[0].Path, got[3].Path)
	}
}

func TestIterateRecipientsFollowsTheRowCursor(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 200, `{"items":[{"row":1,"status":"accepted"},{"row":2,"status":"accepted"}],"nextCursor":"2"}`
		}
		return 200, `{"items":[{"row":3,"status":"accepted"}]}`
	})
	status := ListBroadcastRecipientsParamsStatusAccepted
	var rows []int64
	for r, err := range c.Broadcasts.IterateRecipients(context.Background(), "b1", &ListBroadcastRecipientsParams{Status: &status}) {
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, r.Row)
	}
	got := seen()
	if fmt.Sprint(rows) != "[1 2 3]" || got[0].Query != "status=accepted" || got[1].Query != "cursor=2&status=accepted" {
		t.Fatalf("rows %v, queries %q %q", rows, got[0].Query, got[1].Query)
	}
}

func TestStatsReadsTheBroadcastsFigures(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 503, `{"status":503}`
		}
		return 200, `{"messages":1200,"queued":0,"sending":14,"delivered":1131,"read":802,"failed":41,"expired":14,"cancelled":0,"links":{"tracked":1200,"clicked":318,"clicks":407},"optedOut":6}`
	})
	s, err := c.Broadcasts.Stats(context.Background(), "b1")
	if err != nil || s.Messages != 1200 || s.Delivered != 1131 || s.Read != 802 || s.Links.Clicked != 318 || s.OptedOut != 6 {
		t.Fatalf("got %+v %v", s, err)
	}
	if got := seen(); len(got) != 2 || got[1].Method != http.MethodGet || got[1].Path != "/v1/broadcasts/b1/stats" {
		t.Fatalf("requests %+v", got)
	}
	nf, _ := recorder(t, func(int, *http.Request) (int, string) {
		return 404, `{"status":404,"title":"Not Found","code":"not_found"}`
	})
	if _, err := nf.Broadcasts.Stats(context.Background(), "b2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown broadcast: want ErrNotFound, got %v", err)
	}
	if _, err := nf.Broadcasts.Stats(context.Background(), ".."); err == nil {
		t.Fatal("a path id with a dot segment is refused before any request")
	}
}
