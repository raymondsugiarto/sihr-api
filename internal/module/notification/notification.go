// Package notification is the in-app notification center (PRD 3.7): it persists one row per
// recipient, exposes the signed-in user's inbox, registers push device tokens, and ships the
// Dispatcher, the notify.Notifier that stores, pushes (FCM) and emails (SMTP) every message the
// other modules send. Delivery problems never fail the business request.
package notification

import "time"

// Device platforms.
const (
	PlatformAndroid = "android"
	PlatformIOS     = "ios"
)

const (
	tableNotification = "notification"
	tableDevice       = "device_token"
	tableUser         = "tenant_user"
)

// Notification is one in-app notification of one user (notification).
type Notification struct {
	ID        string
	TenantID  string
	UserID    string
	Type      string
	Title     string
	Body      string
	Data      string // JSON object as text
	ReadAt    *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time
}

// DeviceToken is a push registration token of a user's device (device_token). A live row is an
// active token; soft delete deactivates it.
type DeviceToken struct {
	ID         string
	TenantID   string
	UserID     string
	EmployeeID string
	Platform   string
	Token      string
	AppVersion string
	LastSeenAt time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
	DeletedAt  *time.Time
}

// Recipient is an active tenant user a message is delivered to.
type Recipient struct {
	ID         string
	EmployeeID string
	Email      string
	Role       string
}
