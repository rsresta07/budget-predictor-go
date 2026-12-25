// Package notify sends push notifications through Firebase Cloud Messaging: device tokens, a queue with
// retries that doubles as the in-app list, and rules that decide what to send. Adapted from
// push-notification-kit to Echo and sqlx.
package notify

import "time"

const (
	StatusPending    = "PENDING"
	StatusProcessing = "PROCESSING"
	StatusSent       = "SENT"
	StatusSkipped    = "SKIPPED" // no device, switched off by the user, or too old to matter
	StatusFailed     = "FAILED"  // gave up after maxAttempts
)

// Notification is one line under the bell and one job for the dispatcher.
type Notification struct {
	ID        string     `json:"id" db:"id"`
	UserID    string     `json:"-" db:"user_id"`
	Category  string     `json:"category" db:"category"`
	Title     string     `json:"title" db:"title"`
	Body      string     `json:"body" db:"body"`
	URL       string     `json:"url" db:"url"`
	Tag       string     `json:"-" db:"tag"`
	Attempts  int        `json:"-" db:"attempts"`
	SendAfter time.Time  `json:"-" db:"send_after"`
	ReadAt    *time.Time `json:"read_at" db:"read_at"`
	CreatedAt time.Time  `json:"created_at" db:"created_at"`
}

// Message is what the service worker shows. A later message with the same Tag replaces the earlier one.
type Message struct {
	Title, Body, URL, Tag string
	// ID of the Notification, so tapping it marks it read. Empty for a test.
	ID string
}

// Outcome is what happened to one device.
type Outcome struct {
	Token     string // never log or return it
	MessageID string
	Err       string
	Dead      bool // Firebase no longer knows the device
}

type Pref struct {
	Category    string `json:"category" db:"category"`
	PushEnabled bool   `json:"push_enabled" db:"push_enabled"`
}
