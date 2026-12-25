package notify

import (
	"context"
	"fmt"
	"log"
	"time"
)

const (
	rulesEvery   = 10 * time.Minute
	sendEvery    = 30 * time.Second
	claimSize    = 100
	lockTimeout  = 5 * time.Minute
	maxAttempts  = 5
	staleAfter   = 24 * time.Hour      // after a long outage, old reminders are listed but not pushed
	keepFor      = 90 * 24 * time.Hour // devices not seen and notifications finished before this are removed
	cleanupEvery = 24 * time.Hour
)

// Candidate is a notification that should exist. Key makes it happen once.
type Candidate struct {
	UserID   string
	Category string
	Key      string
	Message  Message
}

// Rule finds what should be sent now. It only reads; it runs every few minutes and returns the same
// candidates again and again, and Key makes that harmless.
type Rule struct {
	Name string
	Find func(ctx context.Context, now time.Time) ([]Candidate, error)
}

type Service struct {
	Repo  *Repository
	push  Pusher
	rules []Rule
}

func NewService(repo *Repository, push Pusher, rules ...Rule) *Service {
	return &Service{Repo: repo, push: push, rules: rules}
}

// Start runs the rules, the queue and the cleanup until ctx ends. All of them run at once on start, so a
// server that was asleep catches up as soon as it wakes.
func (s *Service) Start(ctx context.Context) {
	go func() {
		rules, send, clean := time.NewTicker(rulesEvery), time.NewTicker(sendEvery), time.NewTicker(cleanupEvery)
		defer rules.Stop()
		defer send.Stop()
		defer clean.Stop()
		s.cleanup(ctx)
		s.RunRules(ctx, time.Now())
		s.Deliver(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-rules.C:
				s.RunRules(ctx, time.Now())
				s.Deliver(ctx)
			case <-send.C:
				s.Deliver(ctx)
			case <-clean.C:
				s.cleanup(ctx)
			}
		}
	}()
}

func (s *Service) cleanup(ctx context.Context) {
	if err := s.Repo.Clean(ctx, keepFor); err != nil {
		log.Printf("notify: cleanup: %v", err)
	}
}

// RunRules queues whatever the rules find that was not queued before.
func (s *Service) RunRules(ctx context.Context, now time.Time) {
	for _, rule := range s.rules {
		found, err := rule.Find(ctx, now)
		if err != nil {
			log.Printf("notify: rule %s: %v", rule.Name, err)
			continue
		}
		for _, c := range found {
			if _, err := s.Repo.Enqueue(ctx, c); err != nil {
				log.Printf("notify: rule %s: queue: %v", rule.Name, err)
			}
		}
	}
}

// Deliver sends what is due.
func (s *Service) Deliver(ctx context.Context) {
	rows, err := s.Repo.ClaimDue(ctx, claimSize, lockTimeout)
	if err != nil {
		log.Printf("notify: claim: %v", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	users := make([]string, len(rows))
	for i, n := range rows {
		users[i] = n.UserID
	}
	tokens, err := s.Repo.Tokens(ctx, users)
	var off map[string]bool
	if err == nil {
		off, err = s.Repo.switchedOff(ctx, users)
	}
	for _, n := range rows {
		var saveErr error
		if err != nil {
			saveErr = s.Repo.retry(ctx, n.ID, err.Error(), time.Minute)
		} else {
			saveErr = s.deliver(ctx, n, tokens[n.UserID], off[n.UserID+"|"+n.Category])
		}
		if saveErr != nil {
			log.Printf("notify: %s: %v", n.ID, saveErr) // stays PROCESSING and is claimed again later
		}
	}
}

func (s *Service) deliver(ctx context.Context, n Notification, tokens []string, off bool) error {
	switch {
	case off:
		return s.Repo.finish(ctx, n.ID, StatusSkipped, "switched off")
	case len(tokens) == 0:
		return s.Repo.finish(ctx, n.ID, StatusSkipped, "no device")
	case time.Since(n.CreatedAt) > staleAfter:
		return s.Repo.finish(ctx, n.ID, StatusSkipped, "too old")
	}
	out := s.push.Send(ctx, tokens, Message{Title: n.Title, Body: n.Body, URL: n.URL, Tag: n.Tag, ID: n.ID})
	if err := s.Repo.record(ctx, n.ID, out); err != nil {
		log.Printf("notify: delivery log: %v", err)
	}
	sent, dead, reason := 0, 0, ""
	for _, o := range out {
		switch {
		case o.Err == "":
			sent++
		case o.Dead:
			dead++
		default:
			reason = o.Err
		}
	}
	switch {
	case sent > 0:
		return s.Repo.finish(ctx, n.ID, StatusSent, "")
	case dead == len(out):
		return s.Repo.finish(ctx, n.ID, StatusSkipped, "no device")
	case n.Attempts >= maxAttempts:
		return s.Repo.finish(ctx, n.ID, StatusFailed, reason)
	}
	return s.Repo.retry(ctx, n.ID, reason, time.Duration(1<<n.Attempts)*time.Minute) // 2, 4, 8, 16 minutes
}

// SendNow pushes to all devices of one person without storing anything, and says how many accepted it.
func (s *Service) SendNow(ctx context.Context, userID string, msg Message) (int, error) {
	tokens, err := s.Repo.Tokens(ctx, []string{userID})
	if err != nil || len(tokens[userID]) == 0 {
		return 0, err
	}
	out := s.push.Send(ctx, tokens[userID], msg)
	if err := s.Repo.record(ctx, "", out); err != nil {
		log.Printf("notify: delivery log: %v", err)
	}
	sent := 0
	var failed error
	for _, o := range out {
		if o.Err == "" {
			sent++
		} else if !o.Dead {
			failed = fmt.Errorf("firebase: %s", o.Err)
		}
	}
	if sent > 0 {
		failed = nil
	}
	return sent, failed
}
