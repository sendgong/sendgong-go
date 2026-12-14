package sendgong

import (
	"context"
	"net/http"
	"strings"
)

// Webhook event types of push and the in-app inbox. Decode Event.Data into
// the matching *Data type.
const (
	// EventPushDeviceInvalidated: a provider reported a device's token dead
	// and it was forgotten; the app should register a fresh one.
	EventPushDeviceInvalidated = "push.device.invalidated"
	// EventPushCredentialsInvalid: a provider refused your key (this
	// version); pushes through it stop until you save a new one.
	EventPushCredentialsInvalid = "push.credentials.invalid"
	// EventInAppMessageRead: a contact first read an inbox item.
	EventInAppMessageRead = "inapp.message.read"
)

// PushDeviceInvalidatedData is push.device.invalidated's data: never the token.
type PushDeviceInvalidatedData struct {
	DeviceID     string `json:"deviceId"`
	RecipientRef string `json:"recipientRef"`
	Provider     string `json:"provider"`
	Platform     string `json:"platform"`
	Reason       string `json:"reason"`
	At           string `json:"at"`
}

// PushCredentialsInvalidData is push.credentials.invalid's data.
type PushCredentialsInvalidData struct {
	Provider string `json:"provider"`
	Version  int64  `json:"version"`
	At       string `json:"at"`
}

// InAppMessageReadData is inapp.message.read's data: never the text.
type InAppMessageReadData struct {
	ItemID       string `json:"itemId"`
	MessageID    string `json:"messageId"`
	RecipientRef string `json:"recipientRef"`
	ReadAt       string `json:"readAt"`
}

// PushDevices registers the devices your contacts receive push
// notifications on (/v1/push/devices; push:manage). A contact keeps at most
// ten devices (one more forgets the least recently seen); tokens are stored
// encrypted and never returned. The channel answers 422
// channel_unavailable until it is enabled for your account.
type PushDevices struct{ c *Client }

// Register records a device token for a contact (created when new).
// Registering a known token again only refreshes it, so it is retried.
func (p *PushDevices) Register(ctx context.Context, in RegisterPushDeviceBody, opts ...CallOption) (*PushDeviceView, error) {
	var out PushDeviceView
	return &out, p.c.do(ctx, http.MethodPost, "/v1/push/devices", nil, in, &out, true, opts)
}

// List reads a contact's devices, each token shown by its last six characters.
func (p *PushDevices) List(ctx context.Context, recipientRef string, opts ...CallOption) (*PushDeviceList, error) {
	if strings.TrimSpace(recipientRef) == "" {
		return nil, &ConfigurationError{Msg: "recipientRef is required"}
	}
	var out PushDeviceList
	return &out, p.c.do(ctx, http.MethodGet, "/v1/push/devices", &ListPushDevicesParams{RecipientRef: recipientRef}, nil, &out, false, opts)
}

// Delete forgets one device by id. Deleting twice is harmless.
func (p *PushDevices) Delete(ctx context.Context, id string, opts ...CallOption) error {
	path, err := Path("/v1/push/devices/{id}", id)
	if err != nil {
		return err
	}
	return p.c.do(ctx, http.MethodDelete, path, nil, nil, nil, false, opts)
}

// Unregister forgets a device by its token, as when the user signs out of
// the app. Harmless when the token is unknown, so it is retried.
func (p *PushDevices) Unregister(ctx context.Context, in UnregisterPushDeviceBody, opts ...CallOption) error {
	return p.c.do(ctx, http.MethodPost, "/v1/push/devices/unregister", nil, in, nil, true, opts)
}

// PushCredentials manages your own push keys (/v1/push/credentials;
// channels:manage): a Firebase service account for FCM and an APNs .p8
// key. Keys are sealed on save and never returned. Saving replaces the key
// (Version + 1); sends in flight finish with the old one. A key a provider
// refuses turns invalid (EventPushCredentialsInvalid) until replaced.
type PushCredentials struct{ c *Client }

// Get reads where push keys come from (Source tenant or platform) and each
// key's status and ids.
func (p *PushCredentials) Get(ctx context.Context, opts ...CallOption) (*PushCredentialsResponseBody, error) {
	var out PushCredentialsResponseBody
	return &out, p.c.do(ctx, http.MethodGet, "/v1/push/credentials", nil, nil, &out, false, opts)
}

// SetFCM saves (or replaces) the FCM key: the Firebase service account
// JSON file's text, at most 16 KiB.
func (p *PushCredentials) SetFCM(ctx context.Context, serviceAccountJSON string, opts ...CallOption) (*PushCredentialView, error) {
	var out PushCredentialView
	return &out, p.c.do(ctx, http.MethodPut, "/v1/push/credentials/fcm", nil, PutFCMCredentialBody{ServiceAccountJson: serviceAccountJSON}, &out, false, opts)
}

// SetAPNs saves (or replaces) the APNs key: key id and team id (10
// characters each), bundle id, environment and the .p8 private key (PEM).
func (p *PushCredentials) SetAPNs(ctx context.Context, in PutAPNsCredentialBody, opts ...CallOption) (*PushCredentialView, error) {
	var out PushCredentialView
	return &out, p.c.do(ctx, http.MethodPut, "/v1/push/credentials/apns", nil, in, &out, false, opts)
}

// Delete removes a provider's key (fcm or apns); pushes through it stop.
func (p *PushCredentials) Delete(ctx context.Context, provider DeletePushCredentialsParamsProvider, opts ...CallOption) error {
	path, err := Path("/v1/push/credentials/{provider}", string(provider))
	if err != nil {
		return err
	}
	return p.c.do(ctx, http.MethodDelete, path, nil, nil, nil, false, opts)
}

// SetSettings saves the push settings and answers the push credentials.
// AllowSensitive (off by default) lets sensitive and authentication
// messages (one-time codes) go out as push: a notification shows on a lock
// screen to whoever holds the phone, so until it is on such a send with push
// content is refused (422 validation_failed). Turning it off also skips push
// for one already queued. A PUT, so it is retried.
func (p *PushCredentials) SetSettings(ctx context.Context, in PushSettingsBody, opts ...CallOption) (*PushCredentialsResponseBody, error) {
	var out PushCredentialsResponseBody
	return &out, p.c.do(ctx, http.MethodPut, "/v1/push/settings", nil, in, &out, false, opts)
}

// InApp is the in-app inbox, server side (inapp:manage). The contact's app
// reads it with a Subscriber.
type InApp struct{ c *Client }

// MintToken mints a subscriber token (sgit_…) for one contact, after your
// own sign-in: it reads that contact's inbox and nothing else. Hand it to
// the contact's app; never hand it an API key. TtlSeconds is 60 to 43,200
// (default 3,600). Minting twice is harmless, so it is retried.
func (a *InApp) MintToken(ctx context.Context, in MintInAppTokenBody, opts ...CallOption) (*InAppTokenView, error) {
	if strings.TrimSpace(in.RecipientRef) == "" {
		return nil, &ConfigurationError{Msg: "RecipientRef is required"}
	}
	var out InAppTokenView
	return &out, a.c.do(ctx, http.MethodPost, "/v1/inapp/tokens", nil, in, &out, true, opts)
}
