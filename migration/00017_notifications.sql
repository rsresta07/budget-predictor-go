-- +goose Up
-- +goose StatementBegin
-- One row per browser or installed app that turned notifications on.
CREATE TABLE IF NOT EXISTS push_tokens (
	id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	token TEXT NOT NULL UNIQUE, -- a device where someone else signs in moves to that person
	device_type TEXT NOT NULL DEFAULT 'web',
	user_agent TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS push_tokens_user_idx ON push_tokens (user_id);

-- The list under the bell, and the queue the dispatcher sends from.
CREATE TABLE IF NOT EXISTS notifications (
	id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	category TEXT NOT NULL,
	title TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	url TEXT NOT NULL DEFAULT '/',
	tag TEXT NOT NULL DEFAULT '',
	dedupe_key TEXT UNIQUE, -- makes a reminder go out once however often its rule runs
	status TEXT NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'PROCESSING', 'SENT', 'SKIPPED', 'FAILED')),
	send_after TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	attempts INT NOT NULL DEFAULT 0,
	last_error TEXT,
	locked_at TIMESTAMPTZ,
	sent_at TIMESTAMPTZ,
	read_at TIMESTAMPTZ,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS notifications_due_idx ON notifications (send_after) WHERE status IN ('PENDING', 'PROCESSING');
CREATE INDEX IF NOT EXISTS notifications_inbox_idx ON notifications (user_id, created_at DESC);

-- A missing row means the category is on.
CREATE TABLE IF NOT EXISTS notification_prefs (
	user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	category TEXT NOT NULL,
	push_enabled BOOLEAN NOT NULL,
	PRIMARY KEY (user_id, category)
);

-- One row per device per attempt, for "why did I not get it?". Never holds a full token.
CREATE TABLE IF NOT EXISTS notification_deliveries (
	id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
	notification_id UUID NOT NULL REFERENCES notifications(id) ON DELETE CASCADE,
	token_prefix TEXT NOT NULL,
	status TEXT NOT NULL,
	message_id TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS notification_deliveries_idx ON notification_deliveries (notification_id);
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS notification_deliveries;
DROP TABLE IF EXISTS notification_prefs;
DROP TABLE IF EXISTS notifications;
DROP TABLE IF EXISTS push_tokens;
