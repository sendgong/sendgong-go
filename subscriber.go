package sendgong

import (
	"context"
	"net/http"
	"strings"
)

// SubscriberTokenPrefix starts every in-app subscriber token.
const SubscriberTokenPrefix = "sgit_"

// Subscriber reads one contact's in-app inbox with a subscriber token your
// backend minted (InApp.MintToken): the token is the bearer, and an API
// key is never sent. It opens /v1/inapp/feed only. Tokens are short-lived:
// on ErrAuthentication, mint a fresh one and make a new Subscriber (cheap;
// share an http.Client with WithHTTPClient).
type Subscriber struct{ c *Client }

// NewSubscriber builds a subscriber client for one token. It takes the
// client options (WithBaseURL, WithHTTPClient, WithTimeout, …). An API key
// is refused: it must never reach a contact's app.
func NewSubscriber(token string, opts ...Option) (*Subscriber, error) {
	switch {
	case strings.TrimSpace(token) == "":
		return nil, &ConfigurationError{"the subscriber token is empty"}
	case strings.HasPrefix(token, "sg_") || strings.HasPrefix(token, "nm_"):
		return nil, &ConfigurationError{"that is an API key: a subscriber needs a subscriber token (sgit_…) minted by your backend"}
	case !strings.HasPrefix(token, SubscriberTokenPrefix):
		return nil, &ConfigurationError{"a subscriber token starts with " + SubscriberTokenPrefix}
	}
	c, err := newClient(token, opts)
	if err != nil {
		return nil, err
	}
	return &Subscriber{c}, nil
}

// Feed reads one page of the inbox, newest first, with the unread count
// (capped at 999); pass NextCursor back as After for the next. params may be nil.
func (s *Subscriber) Feed(ctx context.Context, params *GetInappFeedParams, opts ...CallOption) (*InAppFeedBody, error) {
	var out InAppFeedBody
	return &out, s.c.do(ctx, http.MethodGet, "/v1/inapp/feed", params, nil, &out, false, opts)
}

// UnreadCount reads the unread count (capped at 999).
func (s *Subscriber) UnreadCount(ctx context.Context, opts ...CallOption) (*InAppUnreadBody, error) {
	var out InAppUnreadBody
	return &out, s.c.do(ctx, http.MethodGet, "/v1/inapp/feed/unread-count", nil, nil, &out, false, opts)
}

// MarkRead marks an item read; another contact's item is ErrNotFound.
// Marking twice is harmless, so it is retried.
func (s *Subscriber) MarkRead(ctx context.Context, id string, opts ...CallOption) (*InAppItemView, error) {
	return s.mark(ctx, "/v1/inapp/feed/{id}/read", id, opts)
}

// MarkUnread marks an item unread again.
func (s *Subscriber) MarkUnread(ctx context.Context, id string, opts ...CallOption) (*InAppItemView, error) {
	return s.mark(ctx, "/v1/inapp/feed/{id}/unread", id, opts)
}

// MarkAllRead marks up to 200 unread items read, oldest first; call again
// while More is true.
func (s *Subscriber) MarkAllRead(ctx context.Context, opts ...CallOption) (*InAppReadAllBody, error) {
	var out InAppReadAllBody
	return &out, s.c.do(ctx, http.MethodPost, "/v1/inapp/feed/read-all", nil, nil, &out, true, opts)
}

func (s *Subscriber) mark(ctx context.Context, template, id string, opts []CallOption) (*InAppItemView, error) {
	path, err := Path(template, id)
	if err != nil {
		return nil, err
	}
	var out InAppItemView
	return &out, s.c.do(ctx, http.MethodPost, path, nil, nil, &out, true, opts)
}
