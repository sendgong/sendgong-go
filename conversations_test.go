package sendgong

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestConversationsIteratePagesByCursor(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 200, `{"items":[{"id":"c1","channel":"telegram","address":"5550001","status":"open","unread":1,"lastDirection":"inbound","lastMessageAt":"2026-12-14T09:00:00Z","window":{"freeText":true,"templateRequired":false},"version":1,"createdAt":"2026-12-14T09:00:00Z","updatedAt":"2026-12-14T09:00:00Z"}],"nextCursor":"cur-2"}`
		}
		return 200, `{"items":[]}`
	})
	ch := ListConversationsParamsChannel("telegram")
	var ids []string
	for conv, err := range c.Conversations.Iterate(context.Background(), &ListConversationsParams{Channel: &ch}) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, conv.Id)
	}
	got := seen()
	if len(ids) != 1 || ids[0] != "c1" || len(got) != 2 || got[0].Query != "channel=telegram" || got[1].Query != "channel=telegram&cursor=cur-2" {
		t.Fatalf("ids %v, requests %+v", ids, got)
	}
}

func TestConversationReplyWindowClosed(t *testing.T) {
	c, seen := recorder(t, func(int, *http.Request) (int, string) {
		return 409, `{"status":409,"title":"Conflict","detail":"the person last wrote more than 24 hours ago","code":"whatsapp_window_closed"}`
	})
	text := "Are you there?"
	_, err := c.Conversations.Reply(context.Background(), "c1", ConversationReplyBody{Text: &text})
	var apiErr *APIError
	if !errors.Is(err, ErrConflict) || !errors.As(err, &apiErr) || apiErr.Code != "whatsapp_window_closed" {
		t.Fatalf("err %v", err)
	}
	if got := seen(); len(got) != 1 || got[0].Method != http.MethodPost || got[0].Path != "/v1/conversations/c1/messages" || got[0].Body["text"] != text {
		t.Fatalf("requests %+v", got)
	}
}

func TestConversationAssignToNobody(t *testing.T) {
	c, seen := recorder(t, func(int, *http.Request) (int, string) {
		return 200, `{"id":"c1","channel":"whatsapp","address":"+233200000001","status":"open","unread":0,"lastDirection":"inbound","lastMessageAt":"2026-12-14T09:00:00Z","window":{"freeText":false,"templateRequired":true},"version":2,"createdAt":"2026-12-14T09:00:00Z","updatedAt":"2026-12-14T09:00:00Z"}`
	})
	if _, err := c.Conversations.Assign(context.Background(), "c1", nil); err != nil {
		t.Fatal(err)
	}
	got := seen()
	if v, ok := got[0].Body["assigneeId"]; len(got) != 1 || got[0].Path != "/v1/conversations/c1/assign" || !ok || v != nil {
		t.Fatalf("requests %+v", got)
	}
}
