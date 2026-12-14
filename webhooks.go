package sendgong

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"time"
)

// WebhookVerificationError is a webhook that failed verification: never act
// on its body. errors.Is(err, ErrWebhookVerification) matches it.
type WebhookVerificationError struct{ Reason string }

func (e *WebhookVerificationError) Error() string { return "Sendgong webhook: " + e.Reason }

// Is matches ErrWebhookVerification.
func (e *WebhookVerificationError) Is(target error) bool { return target == ErrWebhookVerification }

// ErrWebhookVerification matches every WebhookVerificationError.
var ErrWebhookVerification error = &WebhookVerificationError{Reason: "verification failed"}

// Event is a verified webhook event. Data is the type's payload: decode it
// by Type. A payment.* body is normalised (Type from its event, ID from
// data.eventId); the legacy message.status body arrives whole in Data.
type Event struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	Version    int             `json:"version"`
	OccurredAt string          `json:"occurredAt"`
	Data       json.RawMessage `json:"data"`
}

// VerifiedWebhook is the event with its delivery details.
type VerifiedWebhook struct {
	Event Event
	// ID is the event id to dedupe on, the same on every retry and redrive:
	// the signed body's (an envelope's id, a payment's data.eventId) when
	// IDSigned; for the legacy message.status body, which has none, the
	// unsigned X-Webhook-Id, so dedupe those on their messageId and status.
	ID string
	// IDSigned says ID comes from the signed body.
	IDSigned bool
	// WebhookID is X-Webhook-Id, the event log's cursor
	// (GET /v1/webhook-events?cursor=). Not signed: never dedupe on it alone.
	WebhookID string
	// Attempt is X-Webhook-Attempt: 1 on the first try.
	Attempt int
	// DeliveryID is X-Webhook-Delivery, when sent.
	DeliveryID string
}

type verifySettings struct {
	tolerance time.Duration
	now       func() time.Time
}

// VerifyOption adjusts VerifyWebhook.
type VerifyOption func(*verifySettings)

// WithTolerance is how far the signed timestamp may be from now, either way (default 5 minutes).
func WithTolerance(d time.Duration) VerifyOption { return func(s *verifySettings) { s.tolerance = d } }

// WithNow sets the current time (tests).
func WithNow(now time.Time) VerifyOption {
	return func(s *verifySettings) { s.now = func() time.Time { return now } }
}

var (
	digits = regexp.MustCompile(`^\d{1,12}$`)
	hexSig = regexp.MustCompile(`^(?:[0-9a-fA-F]{2})+$`)
)

// VerifyWebhook checks a webhook from sendgong: payload is the raw body
// exactly as received, header the request's headers, secret the endpoint's.
// The signature is HMAC-SHA256 of "<timestamp>.<body>", compared in constant
// time.
func VerifyWebhook(payload []byte, header http.Header, secret string, opts ...VerifyOption) (*VerifiedWebhook, error) {
	s := verifySettings{tolerance: 5 * time.Minute, now: time.Now}
	for _, o := range opts {
		o(&s)
	}
	fail := func(reason string) (*VerifiedWebhook, error) { return nil, &WebhookVerificationError{Reason: reason} }
	if secret == "" {
		return fail("no webhook secret given")
	}
	ts, sig, id := header.Get("X-Webhook-Timestamp"), header.Get("X-Webhook-Signature"), header.Get("X-Webhook-Id")
	if ts == "" || sig == "" || id == "" {
		return fail("missing webhook headers")
	}
	if !digits.MatchString(ts) {
		return fail("malformed timestamp")
	}
	at, _ := strconv.ParseInt(ts, 10, 64)
	if d := s.now().Sub(time.Unix(at, 0)); d > s.tolerance || -d > s.tolerance {
		return fail("timestamp outside the tolerance")
	}
	if !hexSig.MatchString(sig) {
		return fail("malformed signature")
	}
	got, _ := hex.DecodeString(sig)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(payload)
	if !hmac.Equal(got, mac.Sum(nil)) {
		return fail("signature mismatch")
	}
	// Only the timestamp and the body are signed, so the event's id and type
	// are read from the signed body wherever it has them, and headers that
	// disagree with it are a replay of a captured signature under another id
	// or type: refused. Three bodies exist: the v2 envelope {id, type, ...};
	// payment.* {event, version, data} (data.eventId names the event); and
	// the legacy message.status body, which carries neither.
	var probe struct {
		Type      *string         `json:"type"`
		ID        *string         `json:"id"`
		Event     *string         `json:"event"`
		Version   int             `json:"version"`
		Data      json.RawMessage `json:"data"`
		Timestamp string          `json:"timestamp"`
	}
	if json.Unmarshal(payload, &probe) != nil {
		return fail("body is not a JSON object")
	}
	event := header.Get("X-Webhook-Event")
	var ev Event
	signedID := true
	switch {
	case probe.Type != nil && probe.ID != nil:
		if json.Unmarshal(payload, &ev) != nil {
			return fail("body is not an event")
		}
		if ev.ID != id || (event != "" && event != ev.Type) {
			return fail("headers disagree with the signed event")
		}
	case probe.Type == nil && probe.Event != nil:
		var data struct {
			EventID    string `json:"eventId"`
			OccurredAt string `json:"occurredAt"`
		}
		if json.Unmarshal(probe.Data, &data) != nil || data.EventID == "" {
			return fail("payment event without data.eventId")
		}
		if event != "" && event != *probe.Event {
			return fail("headers disagree with the signed event")
		}
		ev = Event{Type: *probe.Event, ID: data.EventID, Version: probe.Version, OccurredAt: data.OccurredAt, Data: probe.Data}
	case probe.Type == nil && probe.ID == nil && probe.Event == nil && event == "message.status":
		ev = Event{Type: "message.status", ID: id, Version: 1, OccurredAt: probe.Timestamp, Data: json.RawMessage(payload)}
		signedID = false
	default:
		return fail("body is not an event")
	}
	attempt, err := strconv.Atoi(header.Get("X-Webhook-Attempt"))
	if err != nil || attempt < 1 {
		attempt = 1
	}
	return &VerifiedWebhook{Event: ev, ID: ev.ID, IDSigned: signedID, WebhookID: id, Attempt: attempt, DeliveryID: header.Get("X-Webhook-Delivery")}, nil
}
