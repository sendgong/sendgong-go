package sendgong

import (
	"context"
	"iter"
	"net/http"
)

// Conversations is your inbox (/v1/conversations): two-way conversations
// over WhatsApp (through Meta and linked numbers) and Telegram. Reads need
// conversations:read; replies and changes conversations:manage (a reply also
// messages:send).
type Conversations struct{ c *Client }

// List reads one page of conversations, latest activity first (open unless
// params say otherwise); pass NextCursor back as Cursor for the next.
func (v *Conversations) List(ctx context.Context, params *ListConversationsParams, opts ...CallOption) (*ConversationListView, error) {
	var out ConversationListView
	return &out, v.c.do(ctx, http.MethodGet, "/v1/conversations", params, nil, &out, false, opts)
}

// Iterate yields every conversation matching params, fetching a page only
// when the one before it is used up.
func (v *Conversations) Iterate(ctx context.Context, params *ListConversationsParams, opts ...CallOption) iter.Seq2[ConversationView, error] {
	return paginate(func(cursor *string) ([]ConversationView, *string, error) {
		p := ListConversationsParams{}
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

// Summary counts open, unread and your conversations.
func (v *Conversations) Summary(ctx context.Context, opts ...CallOption) (*InboxSummaryView, error) {
	var out InboxSummaryView
	return &out, v.c.do(ctx, http.MethodGet, "/v1/conversations/summary", nil, nil, &out, false, opts)
}

// Assignees lists the members who can be given conversations.
func (v *Conversations) Assignees(ctx context.Context, opts ...CallOption) (*ConversationAssigneesView, error) {
	var out ConversationAssigneesView
	return &out, v.c.do(ctx, http.MethodGet, "/v1/conversations/assignees", nil, nil, &out, false, opts)
}

// Get reads a conversation with what can be sent now (Window).
func (v *Conversations) Get(ctx context.Context, id string, opts ...CallOption) (*ConversationView, error) {
	return v.change(ctx, http.MethodGet, "/v1/conversations/{id}", id, nil, false, opts)
}

// Messages reads one page of a conversation's messages, newest first.
func (v *Conversations) Messages(ctx context.Context, id string, params *ListConversationMessagesParams, opts ...CallOption) (*ConversationMessagesView, error) {
	p, err := Path("/v1/conversations/{id}/messages", id)
	if err != nil {
		return nil, err
	}
	var out ConversationMessagesView
	return &out, v.c.do(ctx, http.MethodGet, p, params, nil, &out, false, opts)
}

// IterateMessages yields every message of a conversation, newest first.
func (v *Conversations) IterateMessages(ctx context.Context, id string, opts ...CallOption) iter.Seq2[ConversationMessageView, error] {
	return paginate(func(cursor *string) ([]ConversationMessageView, *string, error) {
		page, err := v.Messages(ctx, id, &ListConversationMessagesParams{Cursor: cursor}, opts...)
		if err != nil {
			return nil, nil, err
		}
		return deref(page.Items), page.NextCursor, nil
	})
}

// Reply sends text (or, on WhatsApp through Meta, an approved template) on
// the conversation's channel. Free text on WhatsApp through Meta goes only
// within 24 hours of the person's last message: after it, an *APIError
// matching ErrConflict, with Code "whatsapp_window_closed". Retried only with a ClientRef, which
// dedupes it.
func (v *Conversations) Reply(ctx context.Context, id string, reply ConversationReplyBody, opts ...CallOption) (*ConversationReplyView, error) {
	p, err := Path("/v1/conversations/{id}/messages", id)
	if err != nil {
		return nil, err
	}
	var out ConversationReplyView
	return &out, v.c.do(ctx, http.MethodPost, p, nil, reply, &out, reply.ClientRef != nil && *reply.ClientRef != "", opts)
}

// Close ends work on a conversation; the person's next message reopens it.
func (v *Conversations) Close(ctx context.Context, id string, opts ...CallOption) (*ConversationView, error) {
	return v.change(ctx, http.MethodPost, "/v1/conversations/{id}/close", id, nil, true, opts)
}

// Reopen takes a closed conversation up again.
func (v *Conversations) Reopen(ctx context.Context, id string, opts ...CallOption) (*ConversationView, error) {
	return v.change(ctx, http.MethodPost, "/v1/conversations/{id}/reopen", id, nil, true, opts)
}

// MarkRead clears a conversation's unread count.
func (v *Conversations) MarkRead(ctx context.Context, id string, opts ...CallOption) (*ConversationView, error) {
	return v.change(ctx, http.MethodPost, "/v1/conversations/{id}/read", id, nil, true, opts)
}

// Assign gives a conversation to a member, or to nobody (nil).
func (v *Conversations) Assign(ctx context.Context, id string, assigneeID *string, opts ...CallOption) (*ConversationView, error) {
	return v.change(ctx, http.MethodPost, "/v1/conversations/{id}/assign", id, ConversationAssignBody{AssigneeId: assigneeID}, true, opts)
}

func (v *Conversations) change(ctx context.Context, method, template, id string, body any, idempotent bool, opts []CallOption) (*ConversationView, error) {
	p, err := Path(template, id)
	if err != nil {
		return nil, err
	}
	var out ConversationView
	return &out, v.c.do(ctx, method, p, nil, body, &out, idempotent, opts)
}
