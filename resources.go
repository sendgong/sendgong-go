package sendgong

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"net/http"
	"slices"
	"strings"
)

// Messages sends and follows messages (/v1/outbound-messages).
type Messages struct{ c *Client }

// Send sends one message through the channel order. A send is idempotent
// through its ClientRef, which is required: derive it from what the send is
// about (order-1042-shipped), so a retry from anywhere (this client, a job
// runner, a restarted process) reuses it and the message is never sent
// twice. A send without one is refused with *ConfigurationError before any
// request.
func (m *Messages) Send(ctx context.Context, in SendOutboundBody, opts ...CallOption) (*SendOutboundResponseBody, error) {
	if strings.TrimSpace(in.ClientRef) == "" {
		return nil, &ConfigurationError{Msg: "ClientRef is required: give each send your own id, derived from what it is about (for example order-1042-shipped), so a retry never sends it twice"}
	}
	var out SendOutboundResponseBody
	return &out, m.c.do(ctx, http.MethodPost, "/v1/outbound-messages", nil, in, &out, true, opts)
}

// Get reads a message with its attempts and cost.
func (m *Messages) Get(ctx context.Context, id string, opts ...CallOption) (*OutboundMessageView, error) {
	p, err := Path("/v1/outbound-messages/{id}", id)
	if err != nil {
		return nil, err
	}
	var out OutboundMessageView
	return &out, m.c.do(ctx, http.MethodGet, p, nil, nil, &out, false, opts)
}

// Cancel stops a message's further channels. Cancelling twice is harmless.
func (m *Messages) Cancel(ctx context.Context, id string, opts ...CallOption) (*OutboundMessageView, error) {
	p, err := Path("/v1/outbound-messages/{id}/cancel", id)
	if err != nil {
		return nil, err
	}
	var out OutboundMessageView
	return &out, m.c.do(ctx, http.MethodPost, p, nil, nil, &out, true, opts)
}

// List reads one page, newest first; pass NextAfter back as After for the next.
func (m *Messages) List(ctx context.Context, params *ListOutboundMessagesParams, opts ...CallOption) (*ListOutboundResponseBody, error) {
	var out ListOutboundResponseBody
	return &out, m.c.do(ctx, http.MethodGet, "/v1/outbound-messages", params, nil, &out, false, opts)
}

// Iterate yields every message matching params, fetching a page only when
// the one before it is used up; breaking out of the loop stops fetching.
func (m *Messages) Iterate(ctx context.Context, params *ListOutboundMessagesParams, opts ...CallOption) iter.Seq2[OutboundMessageView, error] {
	return paginate(func(after *string) ([]OutboundMessageView, *string, error) {
		p := ListOutboundMessagesParams{}
		if params != nil {
			p = *params
		}
		p.After = after
		page, err := m.List(ctx, &p, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextAfter, nil
	})
}

// FindByClientRef is the message sent under clientRef, or nil when there is none.
func (m *Messages) FindByClientRef(ctx context.Context, clientRef string, opts ...CallOption) (*OutboundMessageView, error) {
	page, err := m.List(ctx, &ListOutboundMessagesParams{ClientRef: &clientRef}, opts...)
	if err != nil {
		return nil, err
	}
	for _, it := range deref(page.Items) {
		if it.ClientRef == clientRef {
			return &it, nil
		}
	}
	return nil, nil
}

// ListPartRows is how many rows a recipient list takes per request;
// UploadList splits a longer list.
const ListPartRows = 2000

// MaxListRows is the most rows a recipient list holds.
const MaxListRows = 10000

// Broadcasts sends one message to many people (/v1/broadcasts,
// /v1/recipient-lists): upload a list (or name contacts with an audience),
// preview, start, and follow each recipient's outcome. Sendgong sends it in
// the background, one message per recipient.
type Broadcasts struct{ c *Client }

// UploadList stores rows (at most MaxListRows) as a list a broadcast can
// take, in parts of ListPartRows. National numbers are read for region
// (ISO 3166 alpha-2, e.g. "GH"). A list is kept for a day unless a broadcast
// takes it. Not retried: a repeated part would add its rows twice.
func (b *Broadcasts) UploadList(ctx context.Context, region string, rows []RecipientRowBody, opts ...CallOption) (*RecipientListView, error) {
	if len(rows) == 0 || len(rows) > MaxListRows {
		return nil, &ConfigurationError{Msg: fmt.Sprintf("a recipient list takes 1 to %d rows, not %d", MaxListRows, len(rows))}
	}
	parts := slices.Collect(slices.Chunk(rows, ListPartRows))
	first := parts[0]
	var list RecipientListView
	if err := b.c.do(ctx, http.MethodPost, "/v1/recipient-lists", nil, CreateRecipientListBody{Region: region, Rows: &first}, &list, false, opts); err != nil {
		return nil, err
	}
	for _, part := range parts[1:] {
		p, err := Path("/v1/recipient-lists/{id}/rows", list.Id)
		if err != nil {
			return nil, err
		}
		if err := b.c.do(ctx, http.MethodPost, p, nil, AppendRecipientListBody{Rows: &part}, &list, false, opts); err != nil {
			return nil, err
		}
	}
	return &list, nil
}

// Preview counts the recipients, prices each channel, and names every
// problem that would stop the broadcast starting. It sends nothing.
func (b *Broadcasts) Preview(ctx context.Context, spec BroadcastSpecBody, opts ...CallOption) (*BroadcastPreviewView, error) {
	var out BroadcastPreviewView
	return &out, b.c.do(ctx, http.MethodPost, "/v1/broadcasts/preview", nil, spec, &out, true, opts)
}

// Issues lists the rows of the spec's list that have something wrong with them.
func (b *Broadcasts) Issues(ctx context.Context, spec BroadcastSpecBody, opts ...CallOption) (*BroadcastIssuesView, error) {
	var out BroadcastIssuesView
	return &out, b.c.do(ctx, http.MethodPost, "/v1/broadcasts/preview/issues", nil, spec, &out, true, opts)
}

// Create starts a broadcast. Its ClientRef is required and names it: derive
// it from what it is about (sunday-reminder-2026-12-14), so a retry returns
// the same broadcast instead of sending twice. Without one,
// *ConfigurationError before any request.
func (b *Broadcasts) Create(ctx context.Context, in StartBroadcastBody, opts ...CallOption) (*BroadcastView, error) {
	if strings.TrimSpace(in.ClientRef) == "" {
		return nil, &ConfigurationError{Msg: "ClientRef is required: name each broadcast after what it is about (for example sunday-reminder-2026-12-14), so a retry never sends it twice"}
	}
	var out BroadcastView
	return &out, b.c.do(ctx, http.MethodPost, "/v1/broadcasts", nil, in, &out, true, opts)
}

// List reads your latest 50 broadcasts.
func (b *Broadcasts) List(ctx context.Context, opts ...CallOption) (*BroadcastListView, error) {
	var out BroadcastListView
	return &out, b.c.do(ctx, http.MethodGet, "/v1/broadcasts", nil, nil, &out, false, opts)
}

// Get reads a broadcast's progress.
func (b *Broadcasts) Get(ctx context.Context, id string, opts ...CallOption) (*BroadcastView, error) {
	return b.change(ctx, http.MethodGet, "/v1/broadcasts/{id}", id, false, opts)
}

// Cancel stops a broadcast and cancels its messages that have not started.
// Cancelling twice is harmless.
func (b *Broadcasts) Cancel(ctx context.Context, id string, opts ...CallOption) (*BroadcastView, error) {
	return b.change(ctx, http.MethodPost, "/v1/broadcasts/{id}/cancel", id, true, opts)
}

// Resume continues a stopped broadcast (out of credit, for example) where it
// stopped. Not retried: a repeat answers 409 once the first has resumed it.
func (b *Broadcasts) Resume(ctx context.Context, id string, opts ...CallOption) (*BroadcastView, error) {
	return b.change(ctx, http.MethodPost, "/v1/broadcasts/{id}/resume", id, false, opts)
}

func (b *Broadcasts) change(ctx context.Context, method, template, id string, idempotent bool, opts []CallOption) (*BroadcastView, error) {
	p, err := Path(template, id)
	if err != nil {
		return nil, err
	}
	var out BroadcastView
	return &out, b.c.do(ctx, method, p, nil, nil, &out, idempotent, opts)
}

// Recipients reads one page of what became of each recipient; pass
// NextAfter back as After for the next.
func (b *Broadcasts) Recipients(ctx context.Context, id string, params *ListBroadcastRecipientsParams, opts ...CallOption) (*BroadcastRecipientsView, error) {
	p, err := Path("/v1/broadcasts/{id}/recipients", id)
	if err != nil {
		return nil, err
	}
	var out BroadcastRecipientsView
	return &out, b.c.do(ctx, http.MethodGet, p, params, nil, &out, false, opts)
}

// IterateRecipients yields every recipient matching params, fetching a page
// only when the one before it is used up.
func (b *Broadcasts) IterateRecipients(ctx context.Context, id string, params *ListBroadcastRecipientsParams, opts ...CallOption) iter.Seq2[BroadcastRecipientView, error] {
	return paginate(func(after *int64) ([]BroadcastRecipientView, *int64, error) {
		p := ListBroadcastRecipientsParams{}
		if params != nil {
			p = *params
		}
		p.After = after
		page, err := b.Recipients(ctx, id, &p, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextAfter, nil
	})
}

// Account reads the workspace (/v1/account, /v1/channels).
type Account struct{ c *Client }

// Get reads the account with its channel balances.
func (a *Account) Get(ctx context.Context, opts ...CallOption) (*AccountResponseBody, error) {
	var out AccountResponseBody
	return &out, a.c.do(ctx, http.MethodGet, "/v1/account", nil, nil, &out, false, opts)
}

// Channels lists the channels the account can send on and why each is or is not used.
func (a *Account) Channels(ctx context.Context, opts ...CallOption) (*ChannelsResponseBody, error) {
	var out ChannelsResponseBody
	return &out, a.c.do(ctx, http.MethodGet, "/v1/channels", nil, nil, &out, false, opts)
}

// WebhookEndpoints manages webhook endpoints (/v1/webhook-endpoints).
type WebhookEndpoints struct{ c *Client }

// Create adds an endpoint. Its secret is in this response only: store it.
// Not retried: a repeat would create a second endpoint.
func (w *WebhookEndpoints) Create(ctx context.Context, in WebhookEndpointCreate, opts ...CallOption) (*CreatedWebhookEndpointResponseBody, error) {
	var out CreatedWebhookEndpointResponseBody
	return &out, w.c.do(ctx, http.MethodPost, "/v1/webhook-endpoints", nil, in, &out, false, opts)
}

// Webhook is the single-URL webhook subscription and its event log
// (/v1/webhook, /v1/webhook-events).
type Webhook struct{ c *Client }

// Set creates or replaces the subscription.
func (w *Webhook) Set(ctx context.Context, in WebhookBody, opts ...CallOption) (*WebhookResponseBody, error) {
	var out WebhookResponseBody
	return &out, w.c.do(ctx, http.MethodPut, "/v1/webhook", nil, in, &out, false, opts)
}

// WebhookEvent is one logged event. Payload is the event body exactly as
// Sendgong sent it (the generated WebhookEventView decodes it to any, which
// loses number precision and key order).
type WebhookEvent struct {
	ID              string          `json:"id"`
	Type            string          `json:"type"`
	Version         int64           `json:"version"`
	Sequence        int64           `json:"sequence"`
	OccurredAt      string          `json:"occurredAt"`
	SubjectID       *string         `json:"subjectId,omitempty"`
	RecipientErased bool            `json:"recipientErased,omitempty"`
	Payload         json.RawMessage `json:"payload"`
}

// WebhookEventPage is one page of the event log.
type WebhookEventPage struct {
	Items     []WebhookEvent `json:"items"`
	NextAfter *string        `json:"nextAfter,omitempty"`
}

// Events reads one page of the event log, to catch up on missed deliveries.
func (w *Webhook) Events(ctx context.Context, params *ListWebhookEventsParams, opts ...CallOption) (*WebhookEventPage, error) {
	var out WebhookEventPage
	return &out, w.c.do(ctx, http.MethodGet, "/v1/webhook-events", params, nil, &out, false, opts)
}

// RequestLogs reads the requests made with this workspace's API keys over
// the last 30 days (/v1/request-logs; account:read).
type RequestLogs struct{ c *Client }

// List reads one page: newest first, older with Before; or with After,
// oldest first and a few seconds behind, for a tail (keep NextAfter).
func (l *RequestLogs) List(ctx context.Context, params *ListRequestLogsParams, opts ...CallOption) (*RequestLogsResponseBody, error) {
	var out RequestLogsResponseBody
	return &out, l.c.do(ctx, http.MethodGet, "/v1/request-logs", params, nil, &out, false, opts)
}

// Email is the batch email endpoint (/v1/email).
type Email struct{ c *Client }

// Send sends an email batch. idempotencyKey makes it safe to retry: the same
// key returns the original batch.
func (e *Email) Send(ctx context.Context, in SendEmailBody, idempotencyKey string, opts ...CallOption) (*SendSmsResponseBody, error) {
	if idempotencyKey == "" {
		return nil, &ConfigurationError{"an email send needs an idempotency key"}
	}
	var out SendSmsResponseBody
	return &out, e.c.do(ctx, http.MethodPost, "/v1/email", nil, in, &out, false, append(opts, WithIdempotencyKey(idempotencyKey)))
}

// Telegram issues Telegram deep links (/v1/telegram/link-tokens).
type Telegram struct{ c *Client }

// CreateLinkToken issues a link a recipient opens to connect their chat.
func (t *Telegram) CreateLinkToken(ctx context.Context, in TelegramLinkTokenBody, opts ...CallOption) (*TelegramLinkTokenResponseBody, error) {
	var out TelegramLinkTokenResponseBody
	return &out, t.c.do(ctx, http.MethodPost, "/v1/telegram/link-tokens", nil, in, &out, false, opts)
}

// paginate walks pages lazily; a missing or zero cursor ends it.
func paginate[T any, C comparable](fetch func(after *C) ([]T, *C, error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var after *C
		for {
			items, next, err := fetch(after)
			if err != nil {
				var zero T
				yield(zero, err)
				return
			}
			for _, it := range items {
				if !yield(it, nil) {
					return
				}
			}
			var zero C
			if next == nil || *next == zero {
				return
			}
			after = next
		}
	}
}

func deref[T any](p *[]T) []T {
	if p == nil {
		return nil
	}
	return *p
}
