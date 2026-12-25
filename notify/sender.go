package notify

import (
	"context"
	"log"
	"strconv"
	"time"

	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/messaging"
	"google.golang.org/api/option"
)

const (
	batchSize  = 500 // Firebase's limit for one call
	sendWait   = 30 * time.Second
	ttlSeconds = 24 * 60 * 60 // a phone that was off longer than this does not get old news
)

// Pusher delivers one message to many devices. Tests use a fake.
type Pusher interface {
	Send(ctx context.Context, tokens []string, msg Message) []Outcome
}

type fcm struct{ client *messaging.Client }

// NewSender connects to Firebase with the service account.
func NewSender(ctx context.Context, cfg Config) (Pusher, error) {
	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: cfg.Web.ProjectID},
		option.WithAuthCredentialsJSON(option.ServiceAccount, cfg.ServiceAccount))
	if err != nil {
		return nil, err
	}
	client, err := app.Messaging(ctx)
	if err != nil {
		return nil, err
	}
	return &fcm{client}, nil
}

func (f *fcm) Send(ctx context.Context, tokens []string, msg Message) []Outcome {
	// Data only: public/sw.js builds the notification, so it looks the same in every browser.
	data := map[string]string{"title": msg.Title, "body": msg.Body, "url": msg.URL, "tag": msg.Tag, "nid": msg.ID}
	push := &messaging.WebpushConfig{Headers: map[string]string{"TTL": strconv.Itoa(ttlSeconds), "Urgency": "high"}}

	out := make([]Outcome, 0, len(tokens))
	for start := 0; start < len(tokens); start += batchSize {
		batch := tokens[start:min(start+batchSize, len(tokens))]
		cctx, cancel := context.WithTimeout(ctx, sendWait)
		res, err := f.client.SendEachForMulticast(cctx, &messaging.MulticastMessage{Tokens: batch, Data: data, Webpush: push})
		cancel()
		if err != nil {
			log.Printf("notify: send: %v", err)
			for _, t := range batch {
				out = append(out, Outcome{Token: t, Err: err.Error()})
			}
			continue
		}
		for i, r := range res.Responses {
			o := Outcome{Token: batch[i], MessageID: r.MessageID}
			if !r.Success {
				o.Err = "unknown error"
				if r.Error != nil {
					o.Err, o.Dead = r.Error.Error(), messaging.IsUnregistered(r.Error)
				}
			}
			out = append(out, o)
		}
	}
	return out
}
