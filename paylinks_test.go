package sendgong

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

const payLinkID = "0193b2c1-7a20-7c3a-8f41-2b6d9e0a7c15"

const payLinkJSON = `{"id":"0193b2c1-7a20-7c3a-8f41-2b6d9e0a7c15","reference":"INV-0142","status":"ready","amountMinor":150050,"currency":"GHS","url":"https://sgo.example/p/4fK9qT2mZx8LbN3c","environment":"test","createdAt":"2026-12-14T09:00:00Z","expiresAt":"2026-12-21T09:00:00Z"`

// A create is idempotent by its reference, so it is retried.
func TestPayLinkCreateIsRetried(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 503, `{"status":503}`
		}
		return 201, payLinkJSON + `,"deduplicated":false}`
	})
	l, err := c.PayLinks.Create(context.Background(), PayLinkBody{Reference: "INV-0142", AmountMinor: 150050})
	if err != nil || l.Id != payLinkID || l.AmountMinor != 150050 {
		t.Fatalf("got %+v %v", l, err)
	}
	if got := seen(); len(got) != 2 || got[0].Path != "/v1/pay-links" || got[0].Body["reference"] != "INV-0142" || got[0].Body["amountMinor"] != float64(150050) {
		t.Fatalf("requests %+v", got)
	}
}

// Iterate follows nextCursor until a page has none.
func TestPayLinkIterateFollowsTheCursor(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 200, `{"items":[` + payLinkJSON + `}],"nextCursor":"next-1"}`
		}
		return 200, `{"items":[` + payLinkJSON + `}]}`
	})
	status := ListPayLinksParamsStatus("ready")
	n := 0
	for l, err := range c.PayLinks.Iterate(context.Background(), &ListPayLinksParams{Status: &status}) {
		if err != nil || l.Id != payLinkID {
			t.Fatalf("got %+v %v", l, err)
		}
		n++
	}
	got := seen()
	if n != 2 || len(got) != 2 || !strings.Contains(got[0].Query, "status=ready") || !strings.Contains(got[1].Query, "cursor=next-1") {
		t.Fatalf("%d links, requests %+v", n, got)
	}
}

// A broadcast asks each recipient for their own amount; its links are
// listed by the broadcast.
func TestBroadcastPayLinks(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 0 {
			return 202, `{"id":"b1","clientRef":"dues-1","status":"queued","source":"list","category":"utility","channels":["sms"],"planned":3,"processed":0,"accepted":0,"refused":0,"skipped":0,"schedule":"now","startedAt":"2026-12-14T09:00:00Z","createdAt":"2026-12-14T09:00:00Z","updatedAt":"2026-12-14T09:00:00Z"}`
		}
		return 200, `{"items":[` + payLinkJSON + `,"broadcastId":"b1"}]}`
	})
	list, text, field := "l1", "Your dues: {{pay_link}}", "due"
	in := StartBroadcastBody{ClientRef: "dues-1", Source: BroadcastSourceBody{List: &list}, Category: "utility", Content: Content{Sms: &SMSContent{SenderId: "Test", Text: &text}},
		PayLink: &BroadcastPayLinkBody{AmountMinorField: &field, Currency: "GHS"}}
	if _, err := c.Broadcasts.Create(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	bid := "b1"
	page, err := c.PayLinks.List(context.Background(), &ListPayLinksParams{BroadcastId: &bid})
	if err != nil || page.Items == nil || len(*page.Items) != 1 || (*page.Items)[0].BroadcastId == nil || *(*page.Items)[0].BroadcastId != "b1" {
		t.Fatalf("got %+v %v", page, err)
	}
	got := seen()
	pl, _ := got[0].Body["payLink"].(map[string]any)
	if len(got) != 2 || pl["amountMinorField"] != "due" || pl["currency"] != "GHS" || !strings.Contains(got[1].Query, "broadcastId=b1") {
		t.Fatalf("requests %+v", got)
	}
}

func TestPayLinkGetAndCancel(t *testing.T) {
	c, seen := recorder(t, func(n int, _ *http.Request) (int, string) {
		if n == 1 {
			return 503, `{"status":503}`
		}
		return 200, payLinkJSON + `}`
	})
	if _, err := c.PayLinks.Get(context.Background(), payLinkID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PayLinks.Cancel(context.Background(), payLinkID); err != nil {
		t.Fatal(err)
	}
	got := seen()
	if len(got) != 3 || got[0].Path != "/v1/pay-links/"+payLinkID || got[1].Path != "/v1/pay-links/"+payLinkID+"/cancel" || got[2].Method != http.MethodPost {
		t.Fatalf("a cancel is retried: %+v", got)
	}
}
