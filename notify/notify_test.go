package notify

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
)

func TestDueOffset(t *testing.T) {
	for _, c := range []struct {
		days, catchUp, want int
		ok                  bool
	}{{3, 1, 0, false}, {2, 1, 2, true}, {1, 1, 2, true}, {1, 0, 0, false}, {0, 1, 0, true}, {-1, 1, 0, true}, {-2, 1, 0, false}, {1, 9, 2, true}} {
		if got, ok := DueOffset(c.days, []int{2, 0}, c.catchUp); ok != c.ok || got != c.want {
			t.Errorf("%+v: %d %v", c, got, ok)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	key := `{"type":"service_account","project_id":"demo","private_key":"very-secret"}`
	set := func(account, api, app, vapid string) (Config, bool, error) {
		t.Setenv("FIREBASE_SERVICE_ACCOUNT", account)
		t.Setenv("FIREBASE_WEB_API_KEY", api)
		t.Setenv("FIREBASE_WEB_APP_ID", app)
		t.Setenv("FIREBASE_WEB_VAPID_KEY", vapid)
		return ConfigFromEnv()
	}
	if _, ok, err := set("", "", "", ""); ok || err != nil {
		t.Errorf("empty: %v %v", ok, err)
	}
	if _, ok, err := set(key, "", "1:2:web:a", "v"); ok || err == nil || !strings.Contains(err.Error(), "FIREBASE_WEB_API_KEY") {
		t.Errorf("partial: %v %v", ok, err)
	}
	for _, account := range []string{key, base64.StdEncoding.EncodeToString([]byte(key))} {
		if cfg, ok, err := set(account, "k", "1:22:web:a", "v"); !ok || err != nil || cfg.Web.MessagingSenderID != "22" || cfg.Web.ProjectID != "demo" {
			t.Errorf("full: %+v %v %v", cfg.Web, ok, err)
		}
	}
	for _, c := range [][2]string{{"{very-secret", "1:22:web:a"}, {"%%very-secret", "1:22:web:a"}, {key, "nonsense"}} {
		if _, ok, err := set(c[0], "k", c[1], "v"); ok || err == nil || strings.Contains(err.Error(), "very-secret") {
			t.Errorf("bad: %v %v", ok, err)
		}
	}
}

type fakePush struct {
	answer func(token string) Outcome
	sent   []string
}

func (f *fakePush) Send(_ context.Context, tokens []string, msg Message) []Outcome {
	var out []Outcome
	for _, t := range tokens {
		f.sent = append(f.sent, t+" "+msg.Title)
		o := Outcome{Token: t}
		if f.answer != nil {
			o = f.answer(t)
		}
		out = append(out, o)
	}
	return out
}

// Needs a throwaway database: TEST_DATABASE_URL=postgres://... go test ./notify
func TestQueue(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	db, err := sqlx.Connect("postgres", url)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(err)
	defer func() { _ = db.Close() }()
	raw, err := os.ReadFile("../migration/00017_notifications.sql")
	must(err)
	up, down, _ := strings.Cut(string(raw), "-- +goose Down")
	db.MustExec(`CREATE EXTENSION IF NOT EXISTS "uuid-ossp"; CREATE TABLE IF NOT EXISTS users (id UUID PRIMARY KEY DEFAULT uuid_generate_v4())`)
	db.MustExec(down)
	db.MustExec(up)

	ctx, repo := context.Background(), NewRepository(db)
	user := func() (id string) { must(db.Get(&id, `INSERT INTO users DEFAULT VALUES RETURNING id`)); return }
	ann, bob := user(), user()
	must(repo.SaveToken(ctx, ann, "shared", "web", ""))
	must(repo.SaveToken(ctx, bob, "shared", "web", "")) // Bob signed in on Ann's browser
	must(repo.SaveToken(ctx, ann, "phone", "pwa", ""))
	must(repo.DeleteToken(ctx, ann, "shared")) // not hers any more
	if got, _ := repo.Tokens(ctx, []string{ann, bob}); len(got[ann]) != 1 || len(got[bob]) != 1 {
		t.Fatalf("tokens: %v", got)
	}
	must(repo.SetPref(ctx, bob, Pref{"bills", true}))
	must(repo.SetPref(ctx, bob, Pref{"bills", false}))

	push := &fakePush{}
	rule := Rule{Name: "r", Find: func(context.Context, time.Time) ([]Candidate, error) {
		return []Candidate{
			{UserID: ann, Category: "bills", Key: "a", Message: Message{Title: "one"}},
			{UserID: bob, Category: "bills", Key: "b", Message: Message{Title: "two"}},
			{UserID: bob, Category: "budget", Key: "c", Message: Message{Title: "three"}},
		}, nil
	}}
	broken := Rule{Name: "broken", Find: func(context.Context, time.Time) ([]Candidate, error) { return nil, errors.New("boom") }}
	svc := NewService(repo, push, broken, rule)
	for range 3 {
		svc.RunRules(ctx, time.Now())
		svc.Deliver(ctx)
	}
	if len(push.sent) != 2 {
		t.Fatalf("want Ann's bill and Bob's budget once each, got %v", push.sent)
	}
	status := func(key string) (s string) {
		must(db.Get(&s, `SELECT status FROM notifications WHERE dedupe_key = $1`, key))
		return
	}
	if status("a") != StatusSent || status("b") != StatusSkipped || status("c") != StatusSent {
		t.Fatalf("status: %s %s %s", status("a"), status("b"), status("c"))
	}

	// The list keeps what was not pushed, and reading is per person.
	items, total, err := repo.Inbox(ctx, bob, 20, 0)
	must(err)
	if total != 2 || len(items) != 2 {
		t.Fatalf("inbox: %d", total)
	}
	must(repo.MarkRead(ctx, ann, items[0].ID))
	if n, _ := repo.Unread(ctx, bob); n != 2 {
		t.Fatalf("Ann read Bob's: %d", n)
	}
	must(repo.MarkRead(ctx, bob, items[0].ID))
	must(repo.MarkRead(ctx, bob, "not-an-id"))
	if n, _ := repo.Unread(ctx, bob); n != 1 {
		t.Fatalf("unread: %d", n)
	}
	must(repo.MarkRead(ctx, bob, ""))
	if n, _ := repo.Unread(ctx, bob); n != 0 {
		t.Fatalf("unread after all: %d", n)
	}

	add := func(key string) {
		_, err := repo.Enqueue(ctx, Candidate{UserID: ann, Category: "bills", Key: key, Message: Message{Title: key}})
		must(err)
	}
	// Firebase trouble: tried again later, given up after five.
	push.answer = func(tk string) Outcome { return Outcome{Token: tk, Err: "down"} }
	add("retry")
	for i := range maxAttempts {
		svc.Deliver(ctx)
		if i < maxAttempts-1 && status("retry") != StatusPending {
			t.Fatalf("try %d: %s", i, status("retry"))
		}
		svc.Deliver(ctx) // waits for its time
		db.MustExec(`UPDATE notifications SET send_after = NOW() WHERE dedupe_key = 'retry'`)
	}
	if status("retry") != StatusFailed {
		t.Fatalf("retry: %s", status("retry"))
	}
	// Too old after an outage.
	push.answer, push.sent = nil, nil
	add("old")
	db.MustExec(`UPDATE notifications SET created_at = NOW() - INTERVAL '2 days' WHERE dedupe_key = 'old'`)
	svc.Deliver(ctx)
	if status("old") != StatusSkipped || len(push.sent) != 0 {
		t.Fatalf("old: %s %v", status("old"), push.sent)
	}
	// A crashed worker's row is taken again.
	add("crash")
	if rows, _ := repo.ClaimDue(ctx, 10, time.Minute); len(rows) != 1 {
		t.Fatal("first claim")
	}
	if rows, _ := repo.ClaimDue(ctx, 10, time.Minute); len(rows) != 0 {
		t.Fatal("claimed twice")
	}
	db.MustExec(`UPDATE notifications SET locked_at = NOW() - INTERVAL '10 minutes' WHERE dedupe_key = 'crash'`)
	svc.Deliver(ctx)
	if status("crash") != StatusSent {
		t.Fatalf("crash: %s", status("crash"))
	}
	// A device Firebase no longer knows is dropped.
	push.answer = func(tk string) Outcome { return Outcome{Token: tk, Err: "gone", Dead: true} }
	add("dead")
	svc.Deliver(ctx)
	if got, _ := repo.Tokens(ctx, []string{ann}); status("dead") != StatusSkipped || len(got[ann]) != 0 {
		t.Fatalf("dead: %s %v", status("dead"), got)
	}
	must(repo.Clean(ctx, time.Hour))
	if _, total, _ := repo.Inbox(ctx, ann, 20, 0); total != 4 {
		t.Fatalf("cleanup kept %d", total)
	}
}
