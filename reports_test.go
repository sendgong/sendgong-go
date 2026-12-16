package sendgong

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const reportID = "0193f6a2-7c1e-7d3a-9a55-2b8c4d1e0f11"

func reportJSON(state string) string {
	return `{"id":"` + reportID + `","state":"` + state + `","from":"2026-12-01T00:00:00Z","to":"2026-12-02T00:00:00Z","timeZone":"Africa/Accra","language":"en","filters":{},"withContent":false,"messages":4,"files":null,"createdAt":"2026-12-02T08:00:00Z","expiresAt":"2026-12-09T08:00:00Z"}`
}

func TestReportsCreateWaitAndDownload(t *testing.T) {
	var gets atomic.Int32
	pdf := bytes.Repeat([]byte("%PDF-1.7 synthetic "), 600_000) // ~11 MB: past the 8 MiB JSON limit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/reports":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(reportJSON("queued")))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/reports/"+reportID:
			state := map[int32]string{1: "queued", 2: "running"}[gets.Add(1)]
			if state == "" {
				state = "ready"
			}
			_, _ = w.Write([]byte(reportJSON(state)))
		case r.URL.Path == "/v1/reports/"+reportID+"/files/pdf":
			if !strings.HasPrefix(r.Header.Get("Accept"), "application/pdf") {
				t.Errorf("accept: %q", r.Header.Get("Accept"))
			}
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(pdf)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c, err := New(testKey, WithBaseURL(srv.URL), withClock(func() float64 { return 0 }, func(context.Context, time.Duration) error { return nil }))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rep, err := c.Reports.Create(ctx, CreateReportBody{From: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)})
	if err != nil || rep.State != ReportViewStateQueued {
		t.Fatalf("create: %+v %v", rep, err)
	}
	done, err := c.Reports.Wait(ctx, rep.Id, time.Second)
	if err != nil || done.State != ReportViewStateReady || gets.Load() != 3 {
		t.Fatalf("wait: %+v %v after %d reads", done, err, gets.Load())
	}
	var buf bytes.Buffer
	n, err := c.Reports.Download(ctx, rep.Id, ReportPDF, &buf)
	if err != nil || n != int64(len(pdf)) || !bytes.Equal(buf.Bytes(), pdf) {
		t.Fatalf("download: %d bytes, %v", n, err)
	}
}

func TestReportsOpenReadsTheProblemAndRetries(t *testing.T) {
	var tries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		if tries.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"title":"Service Unavailable","code":"db_busy"}`))
			return
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"title":"Conflict","detail":"the report is not ready","code":"report_not_ready"}`))
	}))
	t.Cleanup(srv.Close)
	c, err := New(testKey, WithBaseURL(srv.URL), withClock(func() float64 { return 0 }, func(context.Context, time.Duration) error { return nil }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Reports.Open(context.Background(), reportID, ReportXLSX)
	var api *APIError
	if !errors.As(err, &api) || api.StatusCode != http.StatusConflict || api.Code != "report_not_ready" || tries.Load() != 2 {
		t.Fatalf("open: %v after %d tries", err, tries.Load())
	}
}

func TestReportsOpenTimeoutCoversOnlyTheAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(150 * time.Millisecond) // a slow line, longer than the timeout
		_, _ = w.Write([]byte("%PDF-1.7 rest"))
	}))
	t.Cleanup(srv.Close)
	c, err := New(testKey, WithBaseURL(srv.URL), WithTimeout(50*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := c.Reports.Download(context.Background(), reportID, ReportPDF, &buf); err != nil || buf.String() != "%PDF-1.7 rest" {
		t.Fatalf("download: %q %v", buf.String(), err)
	}
}

func TestReportsRefuseABadID(t *testing.T) {
	c, err := New(testKey)
	if err != nil {
		t.Fatal(err)
	}
	var cfg *ConfigurationError
	if _, err := c.Reports.Open(context.Background(), "..", ReportPDF); !errors.As(err, &cfg) {
		t.Fatalf("got %v", err)
	}
}
