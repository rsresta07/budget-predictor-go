package notify

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// WebConfig is what the browser needs to register with Firebase. None of it is secret.
type WebConfig struct {
	APIKey            string `json:"api_key"`
	ProjectID         string `json:"project_id"`
	MessagingSenderID string `json:"messaging_sender_id"`
	AppID             string `json:"app_id"`
	VapidKey          string `json:"vapid_key"`
}

type Config struct {
	ServiceAccount []byte // SECRET: never log or return it
	Web            WebConfig
}

// ConfigFromEnv reads the four FIREBASE_* values. All empty means notifications are off (ok false, no
// error); some missing or unusable is an error that names the variable, never its value.
func ConfigFromEnv() (cfg Config, ok bool, err error) {
	env := func(k string) string { return strings.TrimSpace(os.Getenv(k)) }
	names := []string{"FIREBASE_SERVICE_ACCOUNT", "FIREBASE_WEB_API_KEY", "FIREBASE_WEB_APP_ID", "FIREBASE_WEB_VAPID_KEY"}
	var missing []string
	for _, n := range names {
		if env(n) == "" {
			missing = append(missing, n)
		}
	}
	if len(missing) == len(names) {
		return cfg, false, nil
	}
	if len(missing) > 0 {
		return cfg, false, fmt.Errorf("%s not set", strings.Join(missing, ", "))
	}

	raw := []byte(env(names[0]))
	if raw[0] != '{' {
		if raw, err = base64.StdEncoding.DecodeString(string(raw)); err != nil {
			return cfg, false, fmt.Errorf("%s is neither JSON nor base64", names[0])
		}
	}
	var account struct {
		Type      string `json:"type"`
		ProjectID string `json:"project_id"`
	}
	if json.Unmarshal(raw, &account) != nil || account.Type != "service_account" || account.ProjectID == "" {
		return cfg, false, fmt.Errorf("%s is not a Firebase service account key", names[0])
	}
	// An app ID reads 1:<sender id>:web:<hash>, so the sender needs no variable of its own.
	parts := strings.Split(env(names[2]), ":")
	if len(parts) != 4 || parts[1] == "" || parts[2] != "web" {
		return cfg, false, fmt.Errorf("%s should look like 1:123456:web:abc", names[2])
	}
	return Config{ServiceAccount: raw, Web: WebConfig{
		APIKey: env(names[1]), ProjectID: account.ProjectID, MessagingSenderID: parts[1], AppID: env(names[2]), VapidKey: env(names[3]),
	}}, true, nil
}
