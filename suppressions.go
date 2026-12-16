package sendgong

import (
	"context"
	"iter"
	"net/http"
)

// Suppressions is the account's block list (/v1/suppressions; listing needs
// contacts:read, changes contacts:manage): addresses this account never
// messages on a channel, whoever holds them. A send to one is skipped as
// opted_out, except an authentication message. Addresses are made canonical
// (E.164, or a lower-cased email), so +233 24 123 4567 and 0241234567 are one.
type Suppressions struct{ c *Client }

// List reads one page, newest first; pass NextCursor back as Cursor for the
// next (it is opaque: pass it back as it came). Addresses are masked unless
// the key has messages:content.
func (s *Suppressions) List(ctx context.Context, params *ListSuppressionsParams, opts ...CallOption) (*ListResponseSuppressionViewBody, error) {
	var out ListResponseSuppressionViewBody
	return &out, s.c.do(ctx, http.MethodGet, "/v1/suppressions", params, nil, &out, false, opts)
}

// Iterate yields every suppressed address, newest first, fetching a page
// only when the one before it is used up; breaking out of the loop stops
// fetching.
func (s *Suppressions) Iterate(ctx context.Context, params *ListSuppressionsParams, opts ...CallOption) iter.Seq2[SuppressionView, error] {
	return paginate(func(cursor *string) ([]SuppressionView, *string, error) {
		p := ListSuppressionsParams{}
		if params != nil {
			p = *params
		}
		p.Cursor = cursor
		page, err := s.List(ctx, &p, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextCursor, nil
	})
}

// Add blocks up to 1,000 addresses (phone numbers, E.164 or national in the
// account's region, or emails) on a channel. Duplicates count once, an
// address already listed is Unchanged, and one that is not an address is
// Refused by its index without failing the rest. Adding twice is harmless,
// so it is retried. It holds for every message not yet sent.
func (s *Suppressions) Add(ctx context.Context, channel SuppressionsBodyChannel, addresses []string, opts ...CallOption) (*SuppressionsResultBody, error) {
	return s.change(ctx, "/v1/suppressions", channel, addresses, opts)
}

// Remove unblocks up to 1,000 addresses on a channel, made canonical as when
// added. A contact's own opt-out still holds: this lifts only the account's
// block.
func (s *Suppressions) Remove(ctx context.Context, channel SuppressionsBodyChannel, addresses []string, opts ...CallOption) (*SuppressionsResultBody, error) {
	return s.change(ctx, "/v1/suppressions/remove", channel, addresses, opts)
}

func (s *Suppressions) change(ctx context.Context, route string, channel SuppressionsBodyChannel, addresses []string, opts []CallOption) (*SuppressionsResultBody, error) {
	var out SuppressionsResultBody
	return &out, s.c.do(ctx, http.MethodPost, route, nil, SuppressionsBody{Channel: channel, Addresses: &addresses}, &out, true, opts)
}
