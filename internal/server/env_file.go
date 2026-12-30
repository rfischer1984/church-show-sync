package server

// server.env: settings in the data folder, for a server that no compose.yaml starts. It has the
// environment variables' names, one KEY=value on a line. A real environment variable wins.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const envFile = "server.env"

// readEnvFile is the settings in data's server.env, by name. There's none when there's no file.
func readEnvFile(data string) (map[string]string, error) {
	path := filepath.Join(data, envFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if errors.Is(err, fs.ErrPermission) {
		return nil, fmt.Errorf("can't read the server's settings: %w. Only the server and administrators can. On Windows, open the terminal with Run as administrator", err)
	}
	if err != nil {
		return nil, fmt.Errorf("can't read the server's settings: %w", err)
	}
	set, err := parseEnvFile(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return set, nil
}

func parseEnvFile(b []byte) (map[string]string, error) {
	b = bytes.TrimPrefix(b, []byte("\ufeff")) // Notepad can put it there
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return nil, errors.New("this isn't a plain text file. In Notepad, save it as UTF-8")
	}
	set := map[string]string{}
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || !strings.HasPrefix(key, "SYNC_") || strings.ContainsAny(key, " \t\"'") {
			return nil, fmt.Errorf("line %d must be like SYNC_QUOTA_MB=100", i+1) // not the line, which may have a password
		}
		if key == "SYNC_DATA" {
			return nil, fmt.Errorf("line %d: SYNC_DATA can't be set here, because this file is in the data folder", i+1)
		}
		if _, twice := set[key]; twice {
			return nil, fmt.Errorf("line %d sets %s again", i+1, key)
		}
		if n := len(value); n >= 2 && value[0] == '"' && value[n-1] == '"' {
			value = value[1 : n-1]
		}
		set[key] = value
	}
	return set, nil
}
