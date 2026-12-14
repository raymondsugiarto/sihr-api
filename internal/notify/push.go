package notify

import (
	"context"
	"errors"
)

// ErrInvalidToken is returned by a PushSender when the provider says the device token is no longer
// valid (unregistered app, malformed token). The caller deactivates the token.
var ErrInvalidToken = errors.New("notify: push token is invalid or unregistered")

// PushMessage is one push to one device. Data values must be strings (FCM requirement) and carry
// the event type and deep-link ids only.
type PushMessage struct {
	Token string
	Title string
	Body  string
	Data  map[string]string
}

// PushSender delivers a push to a single device token.
type PushSender interface {
	Send(ctx context.Context, m PushMessage) error
}

// EmailMessage is one plain-text email to one recipient.
type EmailMessage struct {
	To      string
	Subject string
	Body    string
}

// EmailSender delivers one email.
type EmailSender interface {
	Send(ctx context.Context, m EmailMessage) error
}
