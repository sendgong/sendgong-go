package sendgong

import (
	"context"
	"iter"
	"net/http"
)

// Webhook event types of sending domains. Decode Event.Data into
// DomainEventData.
const (
	// EventEmailDomainVerified: a domain was verified; email may now come
	// from any address at it.
	EventEmailDomainVerified = "email.domain.verified"
	// EventEmailDomainFailed: a domain failed verification, or its records
	// went missing for 72 hours; email from it is refused until a recheck
	// verifies it again.
	EventEmailDomainFailed = "email.domain.failed"
)

// DomainEventData is email.domain.verified's and email.domain.failed's data.
type DomainEventData struct {
	DomainID string `json:"domainId"`
	// Name is the domain, in ASCII.
	Name string `json:"name"`
	// Status is "verified" or "failed".
	Status string `json:"status"`
	// FailedReason, when failed: not_verified_in_time, dkim_failed or
	// records_missing.
	FailedReason string `json:"failedReason,omitempty"`
	At           string `json:"at"`
}

// Domains are the account's own sending domains (/v1/domains; reading
// needs account:read, changes account:manage in live mode). Once a domain
// is verified, email may come from any address at it or a subdomain, through
// Sendgong's own email infrastructure, within the account's warm-up cap and
// bounce and complaint limits (EmailSending).
type Domains struct{ c *Client }

// Create claims a domain. The answer lists the DNS records to publish: the
// ownership TXT and the bounce subdomain's MX and SPF at once, the three DKIM
// CNAMEs a few seconds later (Get it again). Checks run every few minutes for
// 72 hours; webhooks email.domain.verified and email.domain.failed tell the
// outcome. Not retried: a repeat of a claim that went through is refused.
func (d *Domains) Create(ctx context.Context, name string, opts ...CallOption) (*SendingDomainView, error) {
	var out SendingDomainView
	return &out, d.c.do(ctx, http.MethodPost, "/v1/domains", nil, AddSendingDomainBody{Name: name}, &out, false, opts)
}

// List reads one page, newest first; pass NextCursor back as Cursor for the
// next.
func (d *Domains) List(ctx context.Context, params *ListDomainsParams, opts ...CallOption) (*ListResponseSendingDomainViewBody, error) {
	var out ListResponseSendingDomainViewBody
	return &out, d.c.do(ctx, http.MethodGet, "/v1/domains", params, nil, &out, false, opts)
}

// Iterate yields every domain, fetching a page only when the one before it
// is used up; breaking out of the loop stops fetching.
func (d *Domains) Iterate(ctx context.Context, params *ListDomainsParams, opts ...CallOption) iter.Seq2[SendingDomainView, error] {
	return paginate(func(cursor *string) ([]SendingDomainView, *string, error) {
		p := ListDomainsParams{}
		if params != nil {
			p = *params
		}
		p.Cursor = cursor
		page, err := d.List(ctx, &p, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextCursor, nil
	})
}

// Get reads one domain with its records and status.
func (d *Domains) Get(ctx context.Context, id string, opts ...CallOption) (*SendingDomainView, error) {
	p, err := Path("/v1/domains/{domainId}", id)
	if err != nil {
		return nil, err
	}
	var out SendingDomainView
	return &out, d.c.do(ctx, http.MethodGet, p, nil, nil, &out, false, opts)
}

// Verify checks the records now instead of at the next scheduled check, at
// most once a minute; a failed domain starts a new 72-hour window. Checking
// twice is harmless, so it is retried.
func (d *Domains) Verify(ctx context.Context, id string, opts ...CallOption) (*SendingDomainView, error) {
	p, err := Path("/v1/domains/{domainId}/verify", id)
	if err != nil {
		return nil, err
	}
	var out SendingDomainView
	return &out, d.c.do(ctx, http.MethodPost, p, nil, nil, &out, true, opts)
}

// Delete removes the domain: email from it is refused from now on.
func (d *Domains) Delete(ctx context.Context, id string, opts ...CallOption) error {
	p, err := Path("/v1/domains/{domainId}", id)
	if err != nil {
		return err
	}
	return d.c.do(ctx, http.MethodDelete, p, nil, nil, nil, false, opts)
}

// EmailSending reads how email from the account's own domains stands
// (GET /v1/email-sending; account:read): whether it is paused, the warm-up
// cap and today's count, the bulk switch, the last 7 days' bounces and
// complaints, and this month's free emails.
func (d *Domains) EmailSending(ctx context.Context, opts ...CallOption) (*EmailSendingView, error) {
	var out EmailSendingView
	return &out, d.c.do(ctx, http.MethodGet, "/v1/email-sending", nil, nil, &out, false, opts)
}
