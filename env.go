package main

import (
	"bufio"
	"errors"
	"net"
	"os"
	"strings"
)

// loadEnvFile reads key=value pairs from .env if present and sets unset environment variables.
func loadEnvFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}

// databaseURL builds the connection string from the DB_* settings.
func databaseURL() (string, error) {
	host, name, user := os.Getenv("DB_HOST"), os.Getenv("DB_NAME"), os.Getenv("DB_USER")
	if host == "" || name == "" || user == "" {
		return "", errors.New("DB_HOST, DB_USER and DB_NAME are required (set them in .env)")
	}
	port := os.Getenv("DB_PORT")
	if port == "" {
		port = "5432"
	}
	mode := os.Getenv("DB_SSLMODE")
	if mode == "" {
		// A password must not cross the internet in the clear, so only this machine may skip TLS.
		mode = "require"
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			mode = "disable"
		}
	}
	quote := func(v string) string {
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
	}
	return "host=" + quote(host) + " port=" + quote(port) + " user=" + quote(user) +
		" password=" + quote(os.Getenv("DB_PASSWORD")) + " dbname=" + quote(name) + " sslmode=" + quote(mode), nil
}
