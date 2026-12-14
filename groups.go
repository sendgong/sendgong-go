package sendgong

import (
	"context"
	"net/http"
)

// ContactGroups are named groups of contacts (/v1/contact-groups; listing
// needs contacts:read, changes contacts:manage). A group is a named tag: its
// members are the contacts whose tags hold its key, so a contact's tags and
// its groups are one thing. Send to groups with an audience's Include and
// Exclude.
type ContactGroups struct{ c *Client }

// maxAudienceRounds bounds AddMatching and RemoveMatching: 40 calls of up to
// 50,000 contacts each.
const maxAudienceRounds = 40

// List reads every group, named or not, with its member count.
func (g *ContactGroups) List(ctx context.Context, opts ...CallOption) (*ListContactGroupsResponse, error) {
	var out ListContactGroupsResponse
	return &out, g.c.do(ctx, http.MethodGet, "/v1/contact-groups", nil, nil, &out, false, opts)
}

// Create makes a group; its key comes from the name ("Choir – Kumasi" is
// choir-kumasi). A name another group has, ignoring case, is 409
// contact_group_invalid; a 501st group 409 contact_group_limit.
func (g *ContactGroups) Create(ctx context.Context, body ContactGroupBody, opts ...CallOption) (*ContactGroupView, error) {
	var out ContactGroupView
	return &out, g.c.do(ctx, http.MethodPost, "/v1/contact-groups", nil, body, &out, false, opts)
}

// Update renames a group or changes its description; its key and members
// stay. It also names a tag set through the API.
func (g *ContactGroups) Update(ctx context.Context, key string, body ContactGroupBody, opts ...CallOption) (*ContactGroupView, error) {
	p, err := Path("/v1/contact-groups/{key}", key)
	if err != nil {
		return nil, err
	}
	var out ContactGroupView
	return &out, g.c.do(ctx, http.MethodPut, p, nil, body, &out, true, opts)
}

// Delete removes a group: it goes at once, and its key comes off the
// members in the background. A group a smart group tests is 409
// contact_group_in_use.
func (g *ContactGroups) Delete(ctx context.Context, key string, opts ...CallOption) error {
	p, err := Path("/v1/contact-groups/{key}", key)
	if err != nil {
		return err
	}
	return g.c.do(ctx, http.MethodDelete, p, nil, nil, nil, false, opts)
}

// AddMembers adds up to 1,000 contacts, by ref. Adding twice is harmless,
// so it is retried; refs that name no contact are counted as Unmatched,
// contacts already in 50 groups as Full.
func (g *ContactGroups) AddMembers(ctx context.Context, key string, refs []string, opts ...CallOption) (*GroupMembershipView, error) {
	return g.members(ctx, key, true, GroupMembersBody{Refs: &refs}, opts)
}

// RemoveMembers takes up to 1,000 contacts out, by ref.
func (g *ContactGroups) RemoveMembers(ctx context.Context, key string, refs []string, opts ...CallOption) (*GroupMembershipView, error) {
	return g.members(ctx, key, false, GroupMembersBody{Refs: &refs}, opts)
}

// AddMatching adds every contact an audience matches, calling again while
// the API says it stopped at its cap (50,000 a call), and answers the
// totals. Capped is true only if it still had more after 40 calls.
func (g *ContactGroups) AddMatching(ctx context.Context, key string, audience AudienceBody, opts ...CallOption) (*GroupMembershipView, error) {
	return g.matching(ctx, key, true, audience, opts)
}

// RemoveMatching takes out every contact an audience matches, as AddMatching.
func (g *ContactGroups) RemoveMatching(ctx context.Context, key string, audience AudienceBody, opts ...CallOption) (*GroupMembershipView, error) {
	return g.matching(ctx, key, false, audience, opts)
}

func (g *ContactGroups) matching(ctx context.Context, key string, add bool, audience AudienceBody, opts []CallOption) (*GroupMembershipView, error) {
	total := GroupMembershipView{}
	for range maxAudienceRounds {
		r, err := g.members(ctx, key, add, GroupMembersBody{Audience: &audience}, opts)
		if err != nil {
			return &total, err
		}
		total.Changed += r.Changed
		total.Full += r.Full
		total.Capped = r.Capped
		if !r.Capped {
			return &total, nil
		}
	}
	return &total, nil
}

func (g *ContactGroups) members(ctx context.Context, key string, add bool, body GroupMembersBody, opts []CallOption) (*GroupMembershipView, error) {
	route := "/v1/contact-groups/{key}/members"
	if !add {
		route += "/remove"
	}
	p, err := Path(route, key)
	if err != nil {
		return nil, err
	}
	var out GroupMembershipView
	return &out, g.c.do(ctx, http.MethodPost, p, nil, body, &out, true, opts)
}
