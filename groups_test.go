package sendgong

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type seen struct {
	method, path string
	body         map[string]any
}

// groupServer answers each request with the next reply and records it.
func groupServer(t *testing.T, replies ...string) (*Client, *[]seen) {
	t.Helper()
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		got = append(got, seen{r.Method, r.URL.EscapedPath(), body})
		reply := replies[min(len(got), len(replies))-1]
		if reply == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	c, err := New(testKey, WithBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	return c, &got
}

func TestContactGroupsCreateAddAndDelete(t *testing.T) {
	c, got := groupServer(t,
		`{"key":"choir-kumasi","name":"Choir – Kumasi","description":"","members":0,"named":true}`,
		`{"changed":2,"full":0,"unmatched":1,"capped":false}`,
		"",
	)
	ctx := context.Background()
	g, err := c.ContactGroups.Create(ctx, ContactGroupBody{Name: "Choir – Kumasi"})
	if err != nil || g.Key != "choir-kumasi" {
		t.Fatalf("create: %+v %v", g, err)
	}
	r, err := c.ContactGroups.AddMembers(ctx, g.Key, []string{"m-1", "m-2", "m-x"})
	if err != nil || r.Changed != 2 || r.Unmatched != 1 {
		t.Fatalf("add: %+v %v", r, err)
	}
	if err := c.ContactGroups.Delete(ctx, g.Key); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /v1/contact-groups", "POST /v1/contact-groups/choir-kumasi/members", "DELETE /v1/contact-groups/choir-kumasi"}
	for i, s := range *got {
		if s.method+" "+s.path != want[i] {
			t.Errorf("call %d: %s %s", i, s.method, s.path)
		}
	}
	if refs := (*got)[1].body["refs"].([]any); len(refs) != 3 {
		t.Errorf("refs sent: %v", (*got)[1].body)
	}
}

func TestContactGroupsMatchingRepeatsWhileCapped(t *testing.T) {
	c, got := groupServer(t,
		`{"changed":50000,"full":3,"unmatched":0,"capped":true}`,
		`{"changed":120,"full":0,"unmatched":0,"capped":false}`,
	)
	youth := "youth"
	include := []AudienceRefBody{{Group: &youth}}
	r, err := c.ContactGroups.RemoveMatching(context.Background(), "choir", AudienceBody{Include: &include})
	if err != nil {
		t.Fatal(err)
	}
	if r.Changed != 50120 || r.Full != 3 || r.Capped {
		t.Errorf("totals: %+v", r)
	}
	if len(*got) != 2 || (*got)[0].path != "/v1/contact-groups/choir/members/remove" {
		t.Fatalf("calls: %+v", *got)
	}
	aud := (*got)[0].body["audience"].(map[string]any)
	if inc := aud["include"].([]any); inc[0].(map[string]any)["group"] != "youth" {
		t.Errorf("audience sent: %v", aud)
	}
}

// A key stays one path segment, whatever it holds: it cannot reach another route.
func TestContactGroupsKeyStaysOneSegment(t *testing.T) {
	c, got := groupServer(t, `{"changed":0,"full":0,"unmatched":1,"capped":false}`)
	_, _ = c.ContactGroups.AddMembers(context.Background(), "../account", []string{"m-1"})
	if len(*got) != 1 || (*got)[0].path != "/v1/contact-groups/..%2Faccount/members" {
		t.Fatalf("calls: %+v", *got)
	}
}
