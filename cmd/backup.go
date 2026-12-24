package cmd

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"budget-predictor/db"

	"github.com/labstack/echo/v4"
)

// Automatic backups: every user gets a JSON backup (the same document /export returns) written to
// BACKUP_DIR/<user id>/ about once a week, newest eight kept. Each user can turn it off.
const (
	backupInterval = 7 * 24 * time.Hour
	backupKeep     = 8
)

var backupFilePattern = regexp.MustCompile(`^budget-\d{8}-\d{6}\.json$`)

func backupRoot() string {
	if d := strings.TrimSpace(os.Getenv("BACKUP_DIR")); d != "" {
		return d
	}
	return "backups"
}

// userBackupDir builds the folder from the id the database gave us, never from client input.
func userBackupDir(userID string) string { return filepath.Join(backupRoot(), userID) }

type BackupFile struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Created string `json:"created"`
}

func listBackups(userID string) []BackupFile {
	out := []BackupFile{}
	entries, err := os.ReadDir(userBackupDir(userID))
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() || !backupFilePattern.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, BackupFile{Name: e.Name(), Size: info.Size(), Created: info.ModTime().UTC().Format(time.RFC3339)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out
}

// runBackup writes one backup file for the user and prunes old ones.
func runBackup(userID string, now time.Time) (BackupFile, error) {
	doc, err := collectBackup(userID)
	if err != nil {
		return BackupFile{}, err
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return BackupFile{}, err
	}
	dir := userBackupDir(userID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return BackupFile{}, err
	}
	name := "budget-" + now.Format("20060102-150405") + ".json"
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return BackupFile{}, err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return BackupFile{}, err
	}
	if _, err := db.DB.Exec(`
		INSERT INTO user_settings (user_id, last_backup_at) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET last_backup_at = EXCLUDED.last_backup_at`, userID, now); err != nil {
		return BackupFile{}, err
	}
	files := listBackups(userID)
	for i := backupKeep; i < len(files); i++ {
		_ = os.Remove(filepath.Join(dir, files[i].Name))
	}
	return BackupFile{Name: name, Size: int64(len(data)), Created: now.UTC().Format(time.RFC3339)}, nil
}

// dueForBackup says whether a user should be backed up now.
func dueForBackup(enabled bool, last *time.Time, now time.Time) bool {
	if !enabled {
		return false
	}
	return last == nil || now.Sub(*last) >= backupInterval
}

// BackupDue backs up every user who has it on and is due. Errors are logged, never fatal.
func BackupDue(now time.Time) {
	var rows []struct {
		ID      string     `db:"id"`
		Enabled bool       `db:"enabled"`
		Last    *time.Time `db:"last"`
	}
	if err := db.DB.Select(&rows, `
		SELECT u.id, COALESCE(s.backup_enabled, TRUE) AS enabled, s.last_backup_at AS last
		FROM users u LEFT JOIN user_settings s ON s.user_id = u.id`); err != nil {
		log.Printf("backup: list users: %v", err)
		return
	}
	for _, r := range rows {
		if !dueForBackup(r.Enabled, r.Last, now) {
			continue
		}
		if _, err := runBackup(r.ID, now); err != nil {
			log.Printf("backup: user %s: %v", r.ID, err)
		}
	}
}

// StartBackupScheduler checks hourly (and once at startup) for users who are due.
func StartBackupScheduler() {
	go func() {
		BackupDue(time.Now())
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for now := range t.C {
			BackupDue(now)
		}
	}()
}

type backupStatus struct {
	Enabled    bool         `json:"enabled"`
	LastBackup string       `json:"last_backup_at"`
	Files      []BackupFile `json:"files"`
}

func loadBackupStatus(userID string) (backupStatus, error) {
	var row struct {
		Enabled bool       `db:"enabled"`
		Last    *time.Time `db:"last"`
	}
	row.Enabled = true
	err := db.DB.Get(&row, `SELECT backup_enabled AS enabled, last_backup_at AS last FROM user_settings WHERE user_id = $1`, userID)
	if err != nil && !strings.Contains(err.Error(), "no rows") {
		return backupStatus{}, err
	}
	st := backupStatus{Enabled: row.Enabled, Files: listBackups(userID)}
	// sqlx leaves a zero time behind when there is no row, so zero means "never".
	if row.Last != nil && !row.Last.IsZero() {
		st.LastBackup = row.Last.UTC().Format(time.RFC3339)
	}
	return st, nil
}

func GetBackupSettingsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	st, err := loadBackupStatus(userID)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, st)
}

// SetBackupSettingsHandler turns automatic backups on or off for the caller only.
func SetBackupSettingsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.Bind(&req); err != nil || req.Enabled == nil {
		return bad(c, "enabled (true or false) is required")
	}
	if _, err := db.DB.Exec(`
		INSERT INTO user_settings (user_id, backup_enabled) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET backup_enabled = EXCLUDED.backup_enabled`, userID, *req.Enabled); err != nil {
		return fail(c, err)
	}
	st, err := loadBackupStatus(userID)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, st)
}

// RunBackupNowHandler makes a backup immediately, whether or not the schedule is on.
func RunBackupNowHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	if _, err := runBackup(userID, time.Now()); err != nil {
		return fail(c, err)
	}
	st, err := loadBackupStatus(userID)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusCreated, st)
}

// DownloadBackupHandler sends one of the caller's own backup files.
func DownloadBackupHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	name := c.Param("name")
	if !backupFilePattern.MatchString(name) {
		return bad(c, "invalid backup name")
	}
	path := filepath.Join(userBackupDir(userID), name)
	if _, err := os.Stat(path); err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "backup not found"})
	}
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.Attachment(path, name)
}
