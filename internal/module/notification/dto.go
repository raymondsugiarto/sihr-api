package notification

import (
	"encoding/json"
	"time"

	"github.com/yourorg/hr-api/internal/pagination"
)

// ListNotificationsInput is GET /notifications. unreadOnly=true hides read notifications.
type ListNotificationsInput struct {
	pagination.Input
	UnreadOnly bool `query:"unreadOnly"`
}

// NotificationOutput is one notification. data holds deep-link ids only (id, employeeId, ...);
// readAt is null while unread.
type NotificationOutput struct {
	ID        string            `json:"id"`
	Type      string            `json:"type"`
	Title     string            `json:"title"`
	Body      string            `json:"body"`
	Data      map[string]string `json:"data"`
	ReadAt    *time.Time        `json:"readAt"`
	CreatedAt time.Time         `json:"createdAt"`
}

// UnreadCountOutput is GET /notifications/unread-count.
type UnreadCountOutput struct {
	Count int64 `json:"count"`
}

// ReadAllOutput is POST /notifications/read-all: how many notifications were marked read.
type ReadAllOutput struct {
	Updated int64 `json:"updated"`
}

// RegisterDeviceInput is POST /devices (register or refresh, idempotent by token).
type RegisterDeviceInput struct {
	Token      string `json:"token"      validate:"required,min=16,max=4096"`
	Platform   string `json:"platform"   validate:"required,oneof=android ios"`
	AppVersion string `json:"appVersion" validate:"omitempty,max=40"`
}

// UnregisterDeviceInput is POST /devices/unregister.
type UnregisterDeviceInput struct {
	Token string `json:"token" validate:"required,min=16,max=4096"`
}

// DeviceOutput is a registered device. The token itself is never returned.
type DeviceOutput struct {
	ID         string    `json:"id"`
	Platform   string    `json:"platform"`
	AppVersion string    `json:"appVersion"`
	LastSeenAt time.Time `json:"lastSeenAt"`
}

// UnregisterDeviceOutput is POST /devices/unregister.
type UnregisterDeviceOutput struct {
	Unregistered bool `json:"unregistered"`
}

func toOutput(n Notification) NotificationOutput {
	data := map[string]string{}
	if n.Data != "" {
		_ = json.Unmarshal([]byte(n.Data), &data)
	}
	var read *time.Time
	if n.ReadAt != nil {
		t := n.ReadAt.UTC()
		read = &t
	}
	return NotificationOutput{ID: n.ID, Type: n.Type, Title: n.Title, Body: n.Body, Data: data, ReadAt: read, CreatedAt: n.CreatedAt.UTC()}
}

func toDeviceOutput(d DeviceToken) DeviceOutput {
	return DeviceOutput{ID: d.ID, Platform: d.Platform, AppVersion: d.AppVersion, LastSeenAt: d.LastSeenAt.UTC()}
}
