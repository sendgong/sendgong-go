# Sendgong Go SDK

`github.com/sendgong/sendgong-go`: SMS, WhatsApp, Telegram and email with
channel fallback, webhooks and billing. No dependencies; Go 1.23+.

```sh
go get github.com/sendgong/sendgong-go@latest
```

```go
import sendgong "github.com/sendgong/sendgong-go"
```

```go
client, err := sendgong.New(os.Getenv("SENDGONG_API_KEY"))
if err != nil {
	return err
}
sent, err := client.Messages.Send(ctx, sendgong.SendOutboundBody{
	ClientRef: "order-1042-shipped", // your id for this send: a retry never sends it twice
	Recipient: sendgong.OutboundRecipientBody{Ref: "cust_1", Phone: sendgong.Ptr("+233200000000")},
	Category:  sendgong.SendOutboundBodyCategoryUtility,
	Content:   sendgong.Content{Sms: &sendgong.SMSContent{SenderId: "YourSender", Text: sendgong.Ptr("Hello")}},
})
```

- **Context first, functional options**: `New(key, WithBaseURL(…), WithTimeout(…),
  WithMaxRetries(…), WithAPIVersion("2026-12-11"), WithHTTPClient(…),
  WithOnRequest(…))`; per call `WithIdempotencyKey`, `WithCallTimeout`, …
- **Retries**: idempotent requests (GET, PUT, DELETE, a send, which is idempotent
  through its `clientRef`, a cancel, anything with an Idempotency-Key) on
  408, 425, 429 and 5xx and on a lost connection. Retry-After is honoured,
  otherwise exponential backoff with full jitter. Default 2 retries.
- **Typed errors**: `errors.Is(err, sendgong.ErrRateLimit)` and the other
  `Err*` kinds; `errors.As` into `*APIError` (status, code, field errors,
  request id, Retry-After), `*ConnectionError`, `*DecodeError`,
  `*ConfigurationError`.
- **Pagination**: `for m, err := range client.Messages.Iterate(ctx, params)`
  (`iter.Seq2`), fetching lazily.
- **Webhooks**: `VerifyWebhook(rawBody, r.Header, secret)` checks the HMAC
  and the timestamp tolerance, then returns the event with its id to dedupe
  on, taken from the signed body (`IDSigned`; the legacy `message.status`
  body has none) and `X-Webhook-Id` as `WebhookID`, the event-log cursor.
- **Any operation**: `client.Do(ctx, method, path, query, body, &out)` with
  `Path("/v1/x/{id}", id)` for safe path parameters.
- **Security**: https only (http for localhost, or `WithInsecureHTTP`), and
  redirects are never followed, so the key cannot leave for another host.

## Development

The models (`models.gen.go`) are generated from
`../openapi.public.3.0.json`, which Sendgong's `task openapi:snapshot`
keeps current. After a spec change, run `go generate ./...`.
`go test ./...` runs the unit tests, the generation check
(`TestModelsAreCurrent`, skipped with `-short`) and the shared conformance
suite (`../conformance`, which needs `node`).
