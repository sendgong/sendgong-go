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

// List reads one page, newest first; pass NextCursor back as Cursor for the next.
func (m *Messages) List(ctx context.Context, params *ListOutboundMessagesParams, opts ...CallOption) (*ListOutboundResponseBody, error) {
	var out ListOutboundResponseBody
	return &out, m.c.do(ctx, http.MethodGet, "/v1/outbound-messages", params, nil, &out, false, opts)
}

// Iterate yields every message matching params, fetching a page only when
// the one before it is used up; breaking out of the loop stops fetching.
func (m *Messages) Iterate(ctx context.Context, params *ListOutboundMessagesParams, opts ...CallOption) iter.Seq2[OutboundMessageView, error] {
	return paginate(func(cursor *string) ([]OutboundMessageView, *string, error) {
		p := ListOutboundMessagesParams{}
		if params != nil {
			p = *params
		}
		p.After = nil
		p.Cursor = cursor
		page, err := m.List(ctx, &p, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextCursor, nil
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

// Stats counts the broadcast's accepted messages by where each is now
// (queued, sending, delivered, failed, expired, cancelled), how many of the
// delivered were read, and what people did with its links. The figures move
// while messages are still sending. Needs messages:send or messages:read.
func (b *Broadcasts) Stats(ctx context.Context, id string, opts ...CallOption) (*BroadcastStatsView, error) {
	p, err := Path("/v1/broadcasts/{id}/stats", id)
	if err != nil {
		return nil, err
	}
	var out BroadcastStatsView
	return &out, b.c.do(ctx, http.MethodGet, p, nil, nil, &out, false, opts)
}

// Recipients reads one page of what became of each recipient; pass
// NextCursor back as Cursor for the next.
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
	return paginate(func(cursor *string) ([]BroadcastRecipientView, *string, error) {
		p := ListBroadcastRecipientsParams{}
		if params != nil {
			p = *params
		}
		p.After = nil
		p.Cursor = cursor
		page, err := b.Recipients(ctx, id, &p, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextCursor, nil
	})
}

// Verifications sends one-time codes along a channel chain (WhatsApp, SMS,
// Telegram) with fallback and checks them (/v1/verifications). Only the
// code's hash is kept.
type Verifications struct{ c *Client }

// Start sends a code. With WithIdempotencyKey (your id for this sign-in, say
// signup-1042) a retry answers the first start (Deduplicated) instead of
// sending a second code, so it is retried; without one it is not.
func (v *Verifications) Start(ctx context.Context, in StartVerificationBody, opts ...CallOption) (*StartVerificationResponseBody, error) {
	var out StartVerificationResponseBody
	return &out, v.c.do(ctx, http.MethodPost, "/v1/verifications", nil, in, &out, false, opts)
}

// Get reads a verification; one past its lifetime reads as expired.
func (v *Verifications) Get(ctx context.Context, id string, opts ...CallOption) (*VerificationView, error) {
	p, err := Path("/v1/verifications/{id}", id)
	if err != nil {
		return nil, err
	}
	var out VerificationView
	return &out, v.c.do(ctx, http.MethodGet, p, nil, nil, &out, false, opts)
}

// Check checks a code. Every outcome is a result (Valid, Reason,
// AttemptsLeft), not an error. Never retried: a wrong code spends an
// attempt, and a repeat of a right one answers already_approved.
func (v *Verifications) Check(ctx context.Context, id, code string, opts ...CallOption) (*CheckVerificationResponseBody, error) {
	p, err := Path("/v1/verifications/{id}/check", id)
	if err != nil {
		return nil, err
	}
	var out CheckVerificationResponseBody
	return &out, v.c.do(ctx, http.MethodPost, p, nil, CheckVerificationBody{Code: code}, &out, false, opts)
}

// Cancel cancels a pending verification. Cancelling twice is harmless.
func (v *Verifications) Cancel(ctx context.Context, id string, opts ...CallOption) (*VerificationView, error) {
	p, err := Path("/v1/verifications/{id}/cancel", id)
	if err != nil {
		return nil, err
	}
	var out VerificationView
	return &out, v.c.do(ctx, http.MethodPost, p, nil, nil, &out, true, opts)
}

// List reads one page of verifications, newest first, each as it stands now
// (a pending one past its expiry reads as expired; never the code or the
// full number); pass NextCursor back as Cursor for the next. Needs
// verify:manage.
func (v *Verifications) List(ctx context.Context, params *ListVerificationsParams, opts ...CallOption) (*ListResponseVerificationViewBody, error) {
	var out ListResponseVerificationViewBody
	return &out, v.c.do(ctx, http.MethodGet, "/v1/verifications", params, nil, &out, false, opts)
}

// Iterate yields every verification, newest first, fetching a page only
// when the one before it is used up; breaking out of the loop stops fetching.
func (v *Verifications) Iterate(ctx context.Context, params *ListVerificationsParams, opts ...CallOption) iter.Seq2[VerificationView, error] {
	return paginate(func(cursor *string) ([]VerificationView, *string, error) {
		p := ListVerificationsParams{}
		if params != nil {
			p = *params
		}
		p.Cursor = cursor
		page, err := v.List(ctx, &p, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextCursor, nil
	})
}

// Settings reads the account's verification settings.
func (v *Verifications) Settings(ctx context.Context, opts ...CallOption) (*VerifySettingsBody, error) {
	var out VerifySettingsBody
	return &out, v.c.do(ctx, http.MethodGet, "/v1/verify-settings", nil, nil, &out, false, opts)
}

// UpdateSettings replaces the verification settings (needs channels:manage).
func (v *Verifications) UpdateSettings(ctx context.Context, in VerifySettingsBody, opts ...CallOption) (*VerifySettingsBody, error) {
	var out VerifySettingsBody
	return &out, v.c.do(ctx, http.MethodPut, "/v1/verify-settings", nil, in, &out, false, opts)
}

// PayLinks asks for payments into your own Paystack account
// (/v1/pay-links): a short link per payment, paid by mobile money or card.
// A link counts as paid only after Paystack's verify call confirms it; the
// payment_link.paid webhook says so once. To send one in a message, set
// PayLink on SendOutboundBody and write {{pay_link}} in the text.
type PayLinks struct{ c *Client }

// Create makes a pay link. The reference is the idempotency key: the same
// reference and request answer the first link (Deduplicated), so a create
// is retried; the reference with another request is 409
// paylink_reference_conflict.
func (l *PayLinks) Create(ctx context.Context, in PayLinkBody, opts ...CallOption) (*CreatePayLinkResponseBody, error) {
	var out CreatePayLinkResponseBody
	return &out, l.c.do(ctx, http.MethodPost, "/v1/pay-links", nil, in, &out, true, opts)
}

// Get reads a pay link.
func (l *PayLinks) Get(ctx context.Context, id string, opts ...CallOption) (*PayLinkView, error) {
	p, err := Path("/v1/pay-links/{id}", id)
	if err != nil {
		return nil, err
	}
	var out PayLinkView
	return &out, l.c.do(ctx, http.MethodGet, p, nil, nil, &out, false, opts)
}

// List reads one page, newest first; pass NextCursor back as Cursor for
// the next.
func (l *PayLinks) List(ctx context.Context, params *ListPayLinksParams, opts ...CallOption) (*PayLinkPage, error) {
	var out PayLinkPage
	return &out, l.c.do(ctx, http.MethodGet, "/v1/pay-links", params, nil, &out, false, opts)
}

// Iterate yields every pay link matching params, fetching a page only when
// the one before it is used up.
func (l *PayLinks) Iterate(ctx context.Context, params *ListPayLinksParams, opts ...CallOption) iter.Seq2[PayLinkView, error] {
	return paginate(func(cursor *string) ([]PayLinkView, *string, error) {
		p := ListPayLinksParams{}
		if params != nil {
			p = *params
		}
		p.Cursor = cursor
		page, err := l.List(ctx, &p, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextCursor, nil
	})
}

// Cancel withdraws an open link. Cancelling twice is harmless; a paid,
// expired or failed link is 409 paylink_not_cancellable.
func (l *PayLinks) Cancel(ctx context.Context, id string, opts ...CallOption) (*PayLinkView, error) {
	p, err := Path("/v1/pay-links/{id}/cancel", id)
	if err != nil {
		return nil, err
	}
	var out PayLinkView
	return &out, l.c.do(ctx, http.MethodPost, p, nil, nil, &out, true, opts)
}

// Account reads the workspace (/v1/account, its balances and prices,
// /v1/usage, /v1/channels) and tops up test credit.
type Account struct{ c *Client }

// Get reads the account with its channel balances.
func (a *Account) Get(ctx context.Context, opts ...CallOption) (*AccountResponseBody, error) {
	var out AccountResponseBody
	return &out, a.c.do(ctx, http.MethodGet, "/v1/account", nil, nil, &out, false, opts)
}

// Balances reads what each channel can spend now (/v1/account/balances):
// posted, held, frozen, available and owed, as decimal strings in minor units.
func (a *Account) Balances(ctx context.Context, opts ...CallOption) (*BalancesResponse, error) {
	var out BalancesResponse
	return &out, a.c.do(ctx, http.MethodGet, "/v1/account/balances", nil, nil, &out, false, opts)
}

// Usage reads daily usage by channel (/v1/usage): up to 92 days, the last
// 30 when params is nil. From and To are YYYY-MM-DD (UTC).
func (a *Account) Usage(ctx context.Context, params *GetUsageParams, opts ...CallOption) (*UsageResponseBody, error) {
	var out UsageResponseBody
	return &out, a.c.do(ctx, http.MethodGet, "/v1/usage", params, nil, &out, false, opts)
}

// ResetTestCredit tops test credit back up (test mode only, once an hour).
// Not retried: a repeat inside the hour is refused.
func (a *Account) ResetTestCredit(ctx context.Context, opts ...CallOption) (*ListResponseTestCreditGrantBody, error) {
	var out ListResponseTestCreditGrantBody
	return &out, a.c.do(ctx, http.MethodPost, "/v1/account/test-credit", nil, nil, &out, false, opts)
}

// Prices lists what one SMS part, email or message of each category costs
// on every channel, as the account is charged now (/v1/account/prices).
func (a *Account) Prices(ctx context.Context, opts ...CallOption) (*PriceListResponse, error) {
	var out PriceListResponse
	return &out, a.c.do(ctx, http.MethodGet, "/v1/account/prices", nil, nil, &out, false, opts)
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

// WebhookEventPage is one page of the event log; pass NextCursor back as
// Cursor for the next.
type WebhookEventPage struct {
	Items []WebhookEvent `json:"items"`
	// Deprecated: use NextCursor (the same value).
	NextAfter *string `json:"nextAfter,omitempty"`
	// NextCursor is the next page's Cursor; absent on the last page.
	NextCursor *string `json:"nextCursor,omitempty"`
}

// Events reads one page of the event log, to catch up on missed deliveries;
// pass NextCursor back as Cursor for the next.
func (w *Webhook) Events(ctx context.Context, params *ListWebhookEventsParams, opts ...CallOption) (*WebhookEventPage, error) {
	var out WebhookEventPage
	return &out, w.c.do(ctx, http.MethodGet, "/v1/webhook-events", params, nil, &out, false, opts)
}

// RequestLogs reads the requests made with this workspace's API keys over
// the last 30 days (/v1/request-logs; account:read).
type RequestLogs struct{ c *Client }

// List reads one page: newest first, older with Cursor (the last page's
// NextCursor); or with After, oldest first and a few seconds behind, for a
// tail (keep NextAfter).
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
func paginate[T any, C comparable](fetch func(cursor *C) ([]T, *C, error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var cursor *C
		for {
			items, next, err := fetch(cursor)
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
			cursor = next
		}
	}
}

func deref[T any](p *[]T) []T {
	if p == nil {
		return nil
	}
	return *p
}
