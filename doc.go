// Package Sendgong is the Go client for the Sendgong messaging API: SMS,
// WhatsApp, Telegram and email with channel fallback, webhooks and billing.
//
//	client, err := sendgong.New(os.Getenv("SENDGONG_API_KEY"))
//	if err != nil { ... }
//	sent, err := client.Messages.Send(ctx, sendgong.SendOutboundBody{
//		ClientRef: "order-1042-shipped", // your id for this send: a retry never sends it twice
//		Recipient: sendgong.OutboundRecipientBody{Ref: "cust_1", Phone: sendgong.Ptr("+233200000000")},
//		Category:  sendgong.SendOutboundBodyCategoryUtility,
//		Content:   sendgong.Content{Sms: &sendgong.SMSContent{SenderId: "YourSender", Text: sendgong.Ptr("Hello")}},
//	})
//
// Every error is typed: test it with errors.Is against the Err* kinds
// (errors.Is(err, sendgong.ErrRateLimit)) or read the details with errors.As
// into *APIError. Idempotent requests are retried on 408, 425, 429 and 5xx
// and on a lost connection, honouring Retry-After; a send is idempotent
// through its ClientRef, which every send must carry.
//
// The models (models.gen.go) are generated from the public OpenAPI
// document; the rest is written by hand. The package has no dependencies.
package sendgong
