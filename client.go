package sendgong

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"time"
)

// DefaultBaseURL is the hosted API.
const DefaultBaseURL = "https://api.sendgong.com"

// Version is this SDK's version, sent in X-Sendgong-Client.
const Version = "0.8.0"

const maxResponseBytes = 8 << 20

// RequestEvent is what the telemetry hook sees for each try: never the key
// or a body.
type RequestEvent struct {
	Method    string
	Path      string
	Attempt   int
	Status    int // 0 when no response arrived
	Duration  time.Duration
	RequestID string
	Err       error
}

type settings struct {
	baseURL       string
	httpClient    *http.Client
	timeout       time.Duration
	maxRetries    int
	apiVersion    string
	headers       http.Header
	onRequest     func(RequestEvent)
	userAgent     string
	allowInsecure bool
	random        func() float64
	sleep         func(context.Context, time.Duration) error
}

// Option configures a Client.
type Option func(*settings) error

// WithBaseURL overrides the hosted API (https; http only for localhost unless WithInsecureHTTP).
func WithBaseURL(u string) Option { return func(s *settings) error { s.baseURL = u; return nil } }

// WithHTTPClient uses your client (its transport, proxy, instrumentation).
// Redirects are never followed: the API key must not follow a Location.
func WithHTTPClient(c *http.Client) Option {
	return func(s *settings) error {
		if c == nil {
			return &ConfigurationError{"nil http client"}
		}
		s.httpClient = c
		return nil
	}
}

// WithTimeout bounds each try (default 30 s; 0 for none beyond the context).
func WithTimeout(d time.Duration) Option {
	return func(s *settings) error {
		if d < 0 {
			return &ConfigurationError{"negative timeout"}
		}
		s.timeout = d
		return nil
	}
}

// WithMaxRetries sets the retries of an idempotent request (default 2; 0 turns retries off).
func WithMaxRetries(n int) Option {
	return func(s *settings) error {
		if n < 0 {
			return &ConfigurationError{"negative retries"}
		}
		s.maxRetries = n
		return nil
	}
}

var datedVersion = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// WithAPIVersion sends Sendgong-Version on every request. Without it, requests
// run on the version the key was pinned to when it was issued.
func WithAPIVersion(v string) Option {
	return func(s *settings) error {
		if !datedVersion.MatchString(v) {
			return &ConfigurationError{"apiVersion must be a dated version such as 2026-12-11"}
		}
		s.apiVersion = v
		return nil
	}
}

// WithHeader adds a header to every request.
func WithHeader(name, value string) Option {
	return func(s *settings) error { s.headers.Add(name, value); return nil }
}

// WithOnRequest is called after every try, for metrics and logs. A panic in
// it is recovered: telemetry never breaks a request.
func WithOnRequest(f func(RequestEvent)) Option {
	return func(s *settings) error { s.onRequest = f; return nil }
}

// WithUserAgent names your application in the User-Agent.
func WithUserAgent(ua string) Option { return func(s *settings) error { s.userAgent = ua; return nil } }

// WithInsecureHTTP allows an http base URL beyond localhost: only for a
// private network between your own services.
func WithInsecureHTTP() Option { return func(s *settings) error { s.allowInsecure = true; return nil } }

// withClock replaces jitter and waiting (tests).
func withClock(random func() float64, sleep func(context.Context, time.Duration) error) Option {
	return func(s *settings) error { s.random, s.sleep = random, sleep; return nil }
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Client calls Sendgong with one API key. It is safe for concurrent use and
// cheap to create: a service acting for many tenants makes one per key and
// shares one http.Client between them (WithHTTPClient).
type Client struct {
	key  string
	base *url.URL
	http *http.Client
	cfg  settings

	Messages         *Messages
	Account          *Account
	WebhookEndpoints *WebhookEndpoints
	Webhook          *Webhook
	Email            *Email
	Telegram         *Telegram
	RequestLogs      *RequestLogs
	Broadcasts       *Broadcasts
	Verifications    *Verifications
	Conversations    *Conversations
	PayLinks         *PayLinks
	PushDevices      *PushDevices
	PushCredentials  *PushCredentials
	InApp            *InApp
	ContactGroups    *ContactGroups
	Domains          *Domains
	Suppressions     *Suppressions
	Reports          *Reports
}

// New builds a client for one API key (sg_test_… or sg_live_…). An in-app
// subscriber token (sgit_…) is refused: read the inbox with NewSubscriber.
func New(apiKey string, opts ...Option) (*Client, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, &ConfigurationError{"apiKey is empty"}
	}
	if strings.HasPrefix(apiKey, SubscriberTokenPrefix) {
		return nil, &ConfigurationError{"that is an in-app subscriber token: read the inbox with NewSubscriber, not the API client"}
	}
	return newClient(apiKey, opts)
}

// newClient builds the transport for a bearer: an API key or, for a
// Subscriber, a subscriber token.
func newClient(bearer string, opts []Option) (*Client, error) {
	apiKey := bearer
	s := settings{baseURL: DefaultBaseURL, timeout: 30 * time.Second, maxRetries: 2, headers: http.Header{}, random: rand.Float64, sleep: wait}
	for _, o := range opts {
		if err := o(&s); err != nil {
			return nil, err
		}
	}
	u, err := url.Parse(strings.TrimRight(s.baseURL, "/"))
	if err != nil || u.Host == "" {
		return nil, &ConfigurationError{"baseURL is not a URL"}
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && (local || s.allowInsecure)) {
		return nil, &ConfigurationError{"baseURL must be an https URL (http only for localhost)"}
	}
	hc := http.Client{}
	if s.httpClient != nil {
		hc = *s.httpClient
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := &Client{key: apiKey, base: u, http: &hc, cfg: s}
	c.Messages, c.Account, c.WebhookEndpoints = &Messages{c}, &Account{c}, &WebhookEndpoints{c}
	c.Webhook, c.Email, c.Telegram, c.RequestLogs = &Webhook{c}, &Email{c}, &Telegram{c}, &RequestLogs{c}
	c.Broadcasts = &Broadcasts{c}
	c.Verifications = &Verifications{c}
	c.Conversations = &Conversations{c}
	c.PayLinks = &PayLinks{c}
	c.PushDevices, c.PushCredentials, c.InApp = &PushDevices{c}, &PushCredentials{c}, &InApp{c}
	c.ContactGroups = &ContactGroups{c}
	c.Domains = &Domains{c}
	c.Suppressions = &Suppressions{c}
	c.Reports = &Reports{c}
	return c, nil
}

// CallOption adjusts one call.
type CallOption func(*callSettings)

type callSettings struct {
	headers        http.Header
	idempotencyKey string
	idempotent     bool
	maxRetries     *int
	timeout        *time.Duration
}

// WithIdempotencyKey sends Idempotency-Key, which makes a POST safe to retry.
func WithIdempotencyKey(k string) CallOption { return func(c *callSettings) { c.idempotencyKey = k } }

// WithCallHeader adds a header to this call.
func WithCallHeader(name, value string) CallOption {
	return func(c *callSettings) { c.headers.Add(name, value) }
}

// WithCallMaxRetries overrides the client's retries for this call.
func WithCallMaxRetries(n int) CallOption { return func(c *callSettings) { c.maxRetries = &n } }

// WithCallTimeout overrides the client's per-try timeout for this call.
func WithCallTimeout(d time.Duration) CallOption { return func(c *callSettings) { c.timeout = &d } }

// Do calls any operation of the API: Do(ctx, "GET", "/v1/account", nil, nil, &out).
// path is used as given (escape your own path parameters with PathEscape or
// build it with Path); query may be nil, a url.Values or a generated *Params
// struct. out may be nil.
func (c *Client) Do(ctx context.Context, method, path string, query any, body, out any, opts ...CallOption) error {
	return c.do(ctx, method, path, query, body, out, false, opts)
}

var dotSegment = regexp.MustCompile(`^\.{1,2}$`)

// Path fills a template's {name} parameters in order, each percent-encoded,
// so a value can never move the request to another path.
func Path(template string, values ...string) (string, error) {
	i := 0
	var bad error
	out := regexp.MustCompile(`\{[^}]+\}`).ReplaceAllStringFunc(template, func(name string) string {
		if i >= len(values) {
			bad = &ConfigurationError{"missing path parameter " + name + " for " + template}
			return ""
		}
		v := values[i]
		i++
		if v == "" || dotSegment.MatchString(v) {
			bad = &ConfigurationError{"path parameter " + name + " is empty or a dot segment"}
			return ""
		}
		return url.PathEscape(v)
	})
	if bad == nil && i != len(values) {
		bad = &ConfigurationError{fmt.Sprintf("%d path values for %s", len(values), template)}
	}
	return out, bad
}

func (c *Client) do(ctx context.Context, method, path string, query any, body, out any, idempotent bool, opts []CallOption) error {
	call := callSettings{headers: http.Header{}, idempotent: idempotent}
	for _, o := range opts {
		o(&call)
	}
	q, err := encodeQuery(query)
	if err != nil {
		return err
	}
	var payload []byte
	if body != nil {
		if payload, err = json.Marshal(body); err != nil {
			return &ConfigurationError{"encoding the body: " + err.Error()}
		}
	}
	u := *c.base
	u.RawPath = strings.TrimRight(c.base.EscapedPath(), "/") + path
	if u.Path, err = url.PathUnescape(u.RawPath); err != nil {
		return &ConfigurationError{"path is not escaped correctly: " + path}
	}
	u.RawQuery = q.Encode()
	retries := 0
	if call.idempotent || idempotentMethod(method) || call.idempotencyKey != "" {
		retries = c.cfg.maxRetries
		if call.maxRetries != nil {
			retries = *call.maxRetries
		}
	}
	timeout := c.cfg.timeout
	if call.timeout != nil {
		timeout = *call.timeout
	}
	for attempt := 0; ; attempt++ {
		res, err := c.try(ctx, method, &u, path, payload, call, timeout, attempt)
		if err == nil {
			return decode(res, out)
		}
		var api *APIError
		var conn *ConnectionError
		switch {
		case ctx.Err() != nil:
			// The caller's context ended: the try's error (a ConnectionError
			// wrapping the context's) or the context's own during a wait.
			return err
		case errors.As(err, &api) && retryableStatus(api.StatusCode) && attempt < retries:
			if err := c.cfg.sleep(ctx, backoff(attempt, api.RetryAfter, api.HasRetryAfter, c.cfg.random)); err != nil {
				return &ConnectionError{Err: err, Timeout: errors.Is(err, context.DeadlineExceeded)}
			}
		case errors.As(err, &conn) && attempt < retries:
			if err := c.cfg.sleep(ctx, backoff(attempt, 0, false, c.cfg.random)); err != nil {
				return &ConnectionError{Err: err, Timeout: errors.Is(err, context.DeadlineExceeded)}
			}
		default:
			return err
		}
	}
}

type response struct {
	status int
	body   []byte
}

func (c *Client) try(ctx context.Context, method string, u *url.URL, path string, payload []byte, call callSettings, timeout time.Duration, attempt int) (response, error) {
	tctx, cancel := ctx, context.CancelFunc(func() {})
	if timeout > 0 {
		tctx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	req, err := c.newRequest(tctx, method, u, payload, call, "application/json")
	if err != nil {
		return response{}, err
	}
	started := time.Now()
	res, err := c.http.Do(req)
	if err != nil {
		cerr := &ConnectionError{Err: err, Timeout: errors.Is(tctx.Err(), context.DeadlineExceeded)}
		c.report(RequestEvent{Method: method, Path: path, Attempt: attempt, Duration: time.Since(started), Err: cerr})
		return response{}, cerr
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	requestID := res.Header.Get("X-Request-Id")
	if err != nil {
		cerr := &ConnectionError{Err: err, Timeout: tctx.Err() == context.DeadlineExceeded}
		c.report(RequestEvent{Method: method, Path: path, Attempt: attempt, Status: res.StatusCode, Duration: time.Since(started), RequestID: requestID, Err: cerr})
		return response{}, cerr
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		c.report(RequestEvent{Method: method, Path: path, Attempt: attempt, Status: res.StatusCode, Duration: time.Since(started), RequestID: requestID})
		return response{status: res.StatusCode, body: raw}, nil
	}
	apiErr := problemError(res, raw)
	c.report(RequestEvent{Method: method, Path: path, Attempt: attempt, Status: res.StatusCode, Duration: time.Since(started), RequestID: requestID, Err: apiErr})
	return response{}, apiErr
}

// newRequest builds one try: the client's headers, the key, the version and
// the call's own headers. accept is the media type a success comes back as.
func (c *Client) newRequest(ctx context.Context, method string, u *url.URL, payload []byte, call callSettings, accept string) (*http.Request, error) {
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, &ConfigurationError{"building the request: " + err.Error()}
	}
	for k, v := range c.cfg.headers {
		req.Header[k] = append([]string(nil), v...)
	}
	req.Header.Set("Accept", accept+", application/problem+json")
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("X-Sendgong-Client", "sdk-go/"+Version)
	ua := "sendgong-go/" + Version
	if c.cfg.userAgent != "" {
		ua = c.cfg.userAgent + " " + ua
	}
	req.Header.Set("User-Agent", ua)
	if c.cfg.apiVersion != "" {
		req.Header.Set("Sendgong-Version", c.cfg.apiVersion)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if call.idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", call.idempotencyKey)
	}
	for k, v := range call.headers {
		req.Header[k] = append([]string(nil), v...)
	}
	return req, nil
}

// problemError reads a failed answer's problem document as an *APIError.
func problemError(res *http.Response, raw []byte) *APIError {
	var p struct {
		Title  string       `json:"title"`
		Detail string       `json:"detail"`
		Code   string       `json:"code"`
		Errors []FieldError `json:"errors"`
	}
	_ = json.Unmarshal(raw, &p)
	ra, has := parseRetryAfter(res.Header.Get("Retry-After"), time.Now())
	return &APIError{StatusCode: res.StatusCode, Kind: kindOf(res.StatusCode, p.Code), Code: p.Code, Title: p.Title, Detail: p.Detail, Errors: p.Errors, RequestID: res.Header.Get("X-Request-Id"), RetryAfter: ra, HasRetryAfter: has}
}

func (c *Client) report(e RequestEvent) {
	if c.cfg.onRequest == nil {
		return
	}
	defer func() { _ = recover() }()
	c.cfg.onRequest(e)
}

func decode(r response, out any) error {
	if out == nil || r.status == http.StatusNoContent || len(bytes.TrimSpace(r.body)) == 0 {
		return nil
	}
	if err := json.Unmarshal(r.body, out); err != nil {
		return &DecodeError{StatusCode: r.status, Err: err}
	}
	return nil
}

// encodeQuery accepts nil, url.Values, or a generated *Params struct (its
// form tags; nil pointers are left out).
func encodeQuery(q any) (url.Values, error) {
	out := url.Values{}
	switch v := q.(type) {
	case nil:
		return out, nil
	case url.Values:
		for k, vs := range v {
			out[k] = append([]string(nil), vs...)
		}
		return out, nil
	}
	rv := reflect.ValueOf(q)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return out, nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return nil, &ConfigurationError{fmt.Sprintf("query must be url.Values or a params struct, not %T", q)}
	}
	for i := range rv.NumField() {
		name, _, _ := strings.Cut(rv.Type().Field(i).Tag.Get("form"), ",")
		if name == "" {
			continue
		}
		f := rv.Field(i)
		if f.Kind() == reflect.Pointer {
			if f.IsNil() {
				continue
			}
			f = f.Elem()
		}
		if f.Kind() == reflect.Slice {
			for j := range f.Len() {
				out.Add(name, fmt.Sprint(f.Index(j).Interface()))
			}
			continue
		}
		out.Set(name, fmt.Sprint(f.Interface()))
	}
	return out, nil
}

// Ptr is a pointer to v, for the models' optional fields.
func Ptr[T any](v T) *T { return &v }
