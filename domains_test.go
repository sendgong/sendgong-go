package sendgong

import (
	"context"
	"encoding/json"
	"testing"
)

const domainJSON = `{"id":"0193f6a2-1c4e-7d2a-9b1f-2c3d4e5f6a7b","name":"mail.example.com","status":"pending_dns","dmarc":"absent","createdAt":"2026-12-17T09:00:00Z","records":[{"purpose":"ownership","type":"TXT","name":"_sendgong.mail.example.com","value":"sendgong-verification=abc","required":true}]}`

func TestDomainsClaimCheckAndRemove(t *testing.T) {
	c, got := groupServer(t, domainJSON, domainJSON, "",
		`{"paused":false,"health":"ok","warmupStep":0,"dailyCap":200,"sentToday":3,"bulkEmail":false,"domainLimit":10,"sent7d":3,"delivered7d":3,"bounced7d":0,"complaints7d":0,"freeEmails":{"allowance":100,"used":3,"eligible":true}}`)
	ctx := context.Background()
	d, err := c.Domains.Create(ctx, "mail.example.com")
	if err != nil || d.Name != "mail.example.com" || d.Records == nil || len(*d.Records) != 1 {
		t.Fatalf("create: %+v %v", d, err)
	}
	if _, err := c.Domains.Verify(ctx, d.Id); err != nil {
		t.Fatal(err)
	}
	if err := c.Domains.Delete(ctx, d.Id); err != nil {
		t.Fatal(err)
	}
	s, err := c.Domains.EmailSending(ctx)
	if err != nil || s.DailyCap == nil || *s.DailyCap != 200 || s.FreeEmails.Used != 3 {
		t.Fatalf("email sending: %+v %v", s, err)
	}
	want := []string{"POST /v1/domains", "POST /v1/domains/" + d.Id + "/verify", "DELETE /v1/domains/" + d.Id, "GET /v1/email-sending"}
	for i, w := range want {
		if (*got)[i].method+" "+(*got)[i].path != w {
			t.Fatalf("call %d: %s %s, want %s", i, (*got)[i].method, (*got)[i].path, w)
		}
	}
	if (*got)[0].body["name"] != "mail.example.com" {
		t.Fatalf("create body: %v", (*got)[0].body)
	}
}

func TestDomainEventDecodes(t *testing.T) {
	var d DomainEventData
	raw := `{"domainId":"0193f6a2-1c4e-7d2a-9b1f-2c3d4e5f6a7b","name":"mail.example.com","status":"failed","failedReason":"dkim_failed","at":"2026-12-17T09:00:00Z"}`
	if err := json.Unmarshal([]byte(raw), &d); err != nil || d.Status != "failed" || d.FailedReason != "dkim_failed" || d.Name != "mail.example.com" {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestDomainsKeepAnIDToOnePathSegment(t *testing.T) {
	c, got := groupServer(t, domainJSON)
	if _, err := c.Domains.Get(context.Background(), "../account"); err != nil {
		t.Fatal(err)
	}
	if p := (*got)[0].path; p != "/v1/domains/..%2Faccount" {
		t.Fatalf("path %s", p)
	}
}

func TestDomainsIterateFollowsTheCursor(t *testing.T) {
	c, got := groupServer(t, `{"items":[`+domainJSON+`],"nextCursor":"c2"}`, `{"items":[`+domainJSON+`]}`)
	n := 0
	for _, err := range c.Domains.Iterate(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != 2 || len(*got) != 2 || (*got)[1].path != "/v1/domains" {
		t.Fatalf("iterated %d over %d calls", n, len(*got))
	}
}
