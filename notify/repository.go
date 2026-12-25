package notify

import (
	"context"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

const (
	maxDevices = 20 // per person; the ones not seen for longest are dropped
	columns    = `id, user_id, category, title, body, url, tag, attempts, send_after, read_at, created_at`
)

// Repository holds all SQL of the package.
type Repository struct{ db *sqlx.DB }

func NewRepository(db *sqlx.DB) *Repository { return &Repository{db} }

// ---- devices ----

func (r *Repository) SaveToken(ctx context.Context, userID, token, deviceType, userAgent string) error {
	if _, err := r.db.ExecContext(ctx, `
		INSERT INTO push_tokens (user_id, token, device_type, user_agent) VALUES ($1, $2, $3, $4)
		ON CONFLICT (token) DO UPDATE SET user_id = EXCLUDED.user_id, device_type = EXCLUDED.device_type,
			user_agent = EXCLUDED.user_agent, updated_at = NOW()`, userID, token, deviceType, userAgent); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, `
		DELETE FROM push_tokens WHERE user_id = $1 AND id NOT IN (
			SELECT id FROM push_tokens WHERE user_id = $1 ORDER BY updated_at DESC LIMIT $2)`, userID, maxDevices)
	return err
}

// DeleteToken removes a device of this person only.
func (r *Repository) DeleteToken(ctx context.Context, userID, token string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM push_tokens WHERE user_id = $1 AND token = $2`, userID, token)
	return err
}

// Tokens returns the devices of each person.
func (r *Repository) Tokens(ctx context.Context, userIDs []string) (map[string][]string, error) {
	var rows []struct {
		UserID string `db:"user_id"`
		Token  string `db:"token"`
	}
	err := r.db.SelectContext(ctx, &rows, `SELECT user_id, token FROM push_tokens WHERE user_id::text = ANY($1)`, pq.Array(userIDs))
	out := map[string][]string{}
	for _, t := range rows {
		out[t.UserID] = append(out[t.UserID], t.Token)
	}
	return out, err
}

// ---- switches per category ----

func (r *Repository) Prefs(ctx context.Context, userID string) ([]Pref, error) {
	out := []Pref{}
	err := r.db.SelectContext(ctx, &out, `SELECT category, push_enabled FROM notification_prefs WHERE user_id = $1`, userID)
	return out, err
}

func (r *Repository) SetPref(ctx context.Context, userID string, p Pref) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO notification_prefs (user_id, category, push_enabled) VALUES ($1, $2, $3)
		ON CONFLICT (user_id, category) DO UPDATE SET push_enabled = EXCLUDED.push_enabled`, userID, p.Category, p.PushEnabled)
	return err
}

// switchedOff holds "user|category" for everything these people turned off.
func (r *Repository) switchedOff(ctx context.Context, userIDs []string) (map[string]bool, error) {
	var keys []string
	err := r.db.SelectContext(ctx, &keys, `SELECT user_id || '|' || category FROM notification_prefs
		WHERE NOT push_enabled AND user_id::text = ANY($1)`, pq.Array(userIDs))
	out := map[string]bool{}
	for _, k := range keys {
		out[k] = true
	}
	return out, err
}

// ---- queue ----

// Enqueue stores a notification and answers false when its key was used before.
func (r *Repository) Enqueue(ctx context.Context, c Candidate) (bool, error) {
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO notifications (user_id, category, title, body, url, tag, dedupe_key) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (dedupe_key) DO NOTHING`, c.UserID, c.Category, c.Message.Title, c.Message.Body, c.Message.URL, c.Message.Tag, c.Key)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ClaimDue takes due rows for this process. SKIP LOCKED lets several servers run without sending twice; a
// row left behind by a crash is taken again after lockTimeout.
func (r *Repository) ClaimDue(ctx context.Context, limit int, lockTimeout time.Duration) ([]Notification, error) {
	var out []Notification
	err := r.db.SelectContext(ctx, &out, `
		UPDATE notifications SET status = 'PROCESSING', locked_at = NOW(), attempts = attempts + 1
		WHERE id IN (
			SELECT id FROM notifications
			WHERE (status = 'PENDING' AND send_after <= NOW())
			   OR (status = 'PROCESSING' AND locked_at < NOW() - $2 * INTERVAL '1 second')
			ORDER BY send_after LIMIT $1 FOR UPDATE SKIP LOCKED)
		RETURNING `+columns, limit, lockTimeout.Seconds())
	return out, err
}

func (r *Repository) finish(ctx context.Context, id, status, reason string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE notifications SET status = $2::text, locked_at = NULL, last_error = NULLIF($3, ''),
		sent_at = CASE WHEN $2::text = 'SENT' THEN NOW() ELSE sent_at END WHERE id = $1`, id, status, reason)
	return err
}

func (r *Repository) retry(ctx context.Context, id, reason string, wait time.Duration) error {
	_, err := r.db.ExecContext(ctx, `UPDATE notifications SET status = 'PENDING', locked_at = NULL, last_error = $2,
		send_after = NOW() + $3 * INTERVAL '1 second' WHERE id = $1`, id, reason, wait.Seconds())
	return err
}

// record drops dead devices and, for a queued notification, logs what happened on each device.
func (r *Repository) record(ctx context.Context, notificationID string, outcomes []Outcome) error {
	for _, o := range outcomes {
		status := StatusSent
		if o.Err != "" {
			status = StatusFailed
		}
		if o.Dead {
			status = "PRUNED"
			if _, err := r.db.ExecContext(ctx, `DELETE FROM push_tokens WHERE token = $1`, o.Token); err != nil {
				return err
			}
		}
		if notificationID == "" {
			continue
		}
		if _, err := r.db.ExecContext(ctx, `INSERT INTO notification_deliveries (notification_id, token_prefix, status, message_id, error)
			VALUES ($1, $2, $3, $4, $5)`, notificationID, o.Token[:min(12, len(o.Token))], status, o.MessageID, o.Err); err != nil {
			return err
		}
	}
	return nil
}

// ---- the list under the bell ----

func (r *Repository) Inbox(ctx context.Context, userID string, limit, offset int) (items []Notification, total int, err error) {
	items = []Notification{}
	if err = r.db.SelectContext(ctx, &items, `SELECT `+columns+` FROM notifications WHERE user_id = $1
		ORDER BY created_at DESC, id LIMIT $2 OFFSET $3`, userID, limit, offset); err != nil {
		return
	}
	err = r.db.GetContext(ctx, &total, `SELECT COUNT(*) FROM notifications WHERE user_id = $1`, userID)
	return
}

func (r *Repository) Unread(ctx context.Context, userID string) (n int, err error) {
	err = r.db.GetContext(ctx, &n, `SELECT COUNT(*) FROM notifications WHERE user_id = $1 AND read_at IS NULL`, userID)
	return
}

// MarkRead marks one notification read, or all of them when id is empty.
func (r *Repository) MarkRead(ctx context.Context, userID, id string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE notifications SET read_at = NOW()
		WHERE user_id = $1 AND read_at IS NULL AND ($2::text = '' OR id::text = $2::text)`, userID, id)
	return err
}

// Clean removes devices not seen, and finished notifications created, before the cutoff.
func (r *Repository) Clean(ctx context.Context, olderThan time.Duration) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM push_tokens WHERE updated_at < NOW() - $1 * INTERVAL '1 second'`, olderThan.Seconds()); err != nil {
		return err
	}
	_, err := r.db.ExecContext(ctx, `DELETE FROM notifications WHERE status IN ('SENT', 'SKIPPED', 'FAILED')
		AND created_at < NOW() - $1 * INTERVAL '1 second'`, olderThan.Seconds())
	return err
}
