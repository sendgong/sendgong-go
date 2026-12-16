package sendgong

import (
	"context"
	"errors"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// ReportFormat is a report file's format.
type ReportFormat = GetReportFileParamsFormat

// The two files of a ready report.
const (
	ReportPDF  ReportFormat = GetReportFileParamsFormatPdf
	ReportXLSX ReportFormat = GetReportFileParamsFormatXlsx
)

// Reports are delivery reports (/v1/reports): the outcome of every message
// of a period, at most 93 days, as a PDF (the figures and the first 2,000
// messages) and an Excel workbook (every message and attempt). sendgong
// makes them in the background; a report and its files are kept 7 days.
// Every call needs messages:read and billing:manage.
type Reports struct{ c *Client }

// Create asks for a report; it comes back queued. From and To are instants
// (the portal sends local midnights in TimeZone). A period longer than 93
// days or ending in the future is 422 report_period_invalid; a fourth report
// while three are being made 409 reports_busy. Not retried unless you pass
// WithIdempotencyKey.
func (r *Reports) Create(ctx context.Context, body CreateReportBody, opts ...CallOption) (*ReportView, error) {
	var out ReportView
	return &out, r.c.do(ctx, http.MethodPost, "/v1/reports", nil, body, &out, false, opts)
}

// List reads one page of reports, newest first; pass NextCursor back as
// Cursor for the next.
func (r *Reports) List(ctx context.Context, params *ListReportsParams, opts ...CallOption) (*ReportPage, error) {
	var out ReportPage
	return &out, r.c.do(ctx, http.MethodGet, "/v1/reports", params, nil, &out, false, opts)
}

// Iterate yields every report still kept, fetching a page only when the one
// before it is used up.
func (r *Reports) Iterate(ctx context.Context, params *ListReportsParams, opts ...CallOption) iter.Seq2[ReportView, error] {
	return paginate(func(cursor *string) ([]ReportView, *string, error) {
		p := ListReportsParams{}
		if params != nil {
			p = *params
		}
		p.Cursor = cursor
		page, err := r.List(ctx, &p, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextCursor, nil
	})
}

// Get reads a report: its state, its figures (from running on) and its
// files (once ready).
func (r *Reports) Get(ctx context.Context, id string, opts ...CallOption) (*ReportView, error) {
	p, err := Path("/v1/reports/{id}", id)
	if err != nil {
		return nil, err
	}
	var out ReportView
	return &out, r.c.do(ctx, http.MethodGet, p, nil, nil, &out, false, opts)
}

// Wait reads the report every interval (at least a second) until it is
// ready or failed, and answers it in that state: check State, and ErrorCode
// when it failed. It stops early when ctx ends.
func (r *Reports) Wait(ctx context.Context, id string, interval time.Duration, opts ...CallOption) (*ReportView, error) {
	interval = max(interval, time.Second)
	for {
		v, err := r.Get(ctx, id, opts...)
		if err != nil || v.State == ReportViewStateReady || v.State == ReportViewStateFailed {
			return v, err
		}
		if err := r.c.cfg.sleep(ctx, interval); err != nil {
			return v, &ConnectionError{Err: err, Timeout: errors.Is(err, context.DeadlineExceeded)}
		}
	}
}

// Open streams a ready report's file: read it, then close it. The client's
// timeout bounds the wait for the answer, not the reading, so a large
// workbook on a slow line is not cut off; ctx bounds both. Before the file
// is ready it is 409 report_not_ready, once deleted 409 report_expired; a
// file with message content you may not read is 403 report_content_forbidden.
func (r *Reports) Open(ctx context.Context, id string, format ReportFormat, opts ...CallOption) (io.ReadCloser, error) {
	p, err := Path("/v1/reports/{id}/files/{format}", id, string(format))
	if err != nil {
		return nil, err
	}
	return r.c.open(ctx, p, format.mediaType(), opts)
}

// Download writes a ready report's file to w and answers its size.
func (r *Reports) Download(ctx context.Context, id string, format ReportFormat, w io.Writer, opts ...CallOption) (int64, error) {
	body, err := r.Open(ctx, id, format, opts...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = body.Close() }()
	n, err := io.Copy(w, body)
	if err != nil {
		return n, &ConnectionError{Err: err, Timeout: errors.Is(err, context.DeadlineExceeded)}
	}
	return n, nil
}

func (f GetReportFileParamsFormat) mediaType() string {
	if f == ReportXLSX {
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	}
	return "application/pdf"
}

// open GETs a file and hands back its body unread. It retries as any GET
// does until an answer starts; the per-try timeout covers only the wait for
// the answer's headers.
func (c *Client) open(ctx context.Context, path, accept string, opts []CallOption) (io.ReadCloser, error) {
	call := callSettings{headers: http.Header{}}
	for _, o := range opts {
		o(&call)
	}
	u := *c.base
	u.RawPath = strings.TrimRight(c.base.EscapedPath(), "/") + path
	var err error
	if u.Path, err = url.PathUnescape(u.RawPath); err != nil {
		return nil, &ConfigurationError{"path is not escaped correctly: " + path}
	}
	retries := c.cfg.maxRetries
	if call.maxRetries != nil {
		retries = *call.maxRetries
	}
	timeout := c.cfg.timeout
	if call.timeout != nil {
		timeout = *call.timeout
	}
	for attempt := 0; ; attempt++ {
		body, err := c.openOnce(ctx, &u, path, accept, call, timeout, attempt)
		if err == nil {
			return body, nil
		}
		var api *APIError
		var conn *ConnectionError
		var wait time.Duration
		switch {
		case ctx.Err() != nil || attempt >= retries:
			return nil, err
		case errors.As(err, &api) && retryableStatus(api.StatusCode):
			wait = backoff(attempt, api.RetryAfter, api.HasRetryAfter, c.cfg.random)
		case errors.As(err, &conn):
			wait = backoff(attempt, 0, false, c.cfg.random)
		default:
			return nil, err
		}
		if err := c.cfg.sleep(ctx, wait); err != nil {
			return nil, &ConnectionError{Err: err, Timeout: errors.Is(err, context.DeadlineExceeded)}
		}
	}
}

func (c *Client) openOnce(ctx context.Context, u *url.URL, path, accept string, call callSettings, timeout time.Duration, attempt int) (io.ReadCloser, error) {
	tctx, cancel := context.WithCancel(ctx)
	var timedOut atomic.Bool
	var timer *time.Timer
	if timeout > 0 {
		timer = time.AfterFunc(timeout, func() { timedOut.Store(true); cancel() })
	}
	req, err := c.newRequest(tctx, http.MethodGet, u, nil, call, accept)
	if err != nil {
		cancel()
		return nil, err
	}
	started := time.Now()
	res, err := c.http.Do(req)
	if timer != nil && !timer.Stop() && err == nil {
		// The timer fired as the answer arrived: its body is already cancelled.
		_ = res.Body.Close()
		err = context.DeadlineExceeded
	}
	if err != nil {
		cancel()
		cerr := &ConnectionError{Err: err, Timeout: timedOut.Load() || errors.Is(err, context.DeadlineExceeded)}
		c.report(RequestEvent{Method: http.MethodGet, Path: path, Attempt: attempt, Duration: time.Since(started), Err: cerr})
		return nil, cerr
	}
	requestID := res.Header.Get("X-Request-Id")
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
		_ = res.Body.Close()
		cancel()
		apiErr := problemError(res, raw)
		c.report(RequestEvent{Method: http.MethodGet, Path: path, Attempt: attempt, Status: res.StatusCode, Duration: time.Since(started), RequestID: requestID, Err: apiErr})
		return nil, apiErr
	}
	c.report(RequestEvent{Method: http.MethodGet, Path: path, Attempt: attempt, Status: res.StatusCode, Duration: time.Since(started), RequestID: requestID})
	return &fileBody{ReadCloser: res.Body, cancel: cancel}, nil
}

// fileBody releases the request's context when the caller closes it.
type fileBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (f *fileBody) Close() error {
	err := f.ReadCloser.Close()
	f.cancel()
	return err
}
