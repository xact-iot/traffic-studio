package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// envLine splits a KEY=VALUE line of a .env file. Blank lines, comments and
// lines without "=" return ok false. An "export " prefix and matching quotes
// around the value are removed, as the shell would when sourcing the file.
func envLine(line string) (key, value string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	line = strings.TrimPrefix(line, "export ")
	key, value, ok = strings.Cut(line, "=")
	key = strings.TrimSpace(key)
	if !ok || key == "" || strings.ContainsAny(key, " \t") {
		return "", "", false
	}
	value = strings.TrimSpace(value)
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		value = value[1 : len(value)-1]
	}
	return key, value, true
}

// readEnvFile returns the settings in a .env file. A missing file is not an
// error and returns an empty map.
func readEnvFile(path string) (map[string]string, error) {
	out := map[string]string{}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := envLine(sc.Text()); ok {
			out[k] = v
		}
	}
	return out, sc.Err()
}

// loadEnvFile sets the settings in a .env file as environment variables.
// Variables already set in the environment win, so a value can be
// overridden for one command. The Windows start script uses this
// (TRAFFIC_ENV_FILE) because cmd.exe cannot source a .env file safely.
func loadEnvFile(path string) error {
	vars, err := readEnvFile(path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for k, v := range vars {
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	}
	return nil
}

// setEnvValue returns the content of a .env file with key set to value. The
// first active KEY= line is replaced; otherwise the setting is appended.
// Windows (CRLF) line ends are kept.
func setEnvValue(content, key, value string) string {
	eol := "\n"
	if strings.Contains(content, "\r\n") {
		eol = "\r\n"
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if k, _, ok := envLine(line); ok && k == key {
			lines[i] = key + "=" + value + line[len(strings.TrimRight(line, "\r")):]
			return strings.Join(lines, "\n")
		}
	}
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += eol
	}
	return content + key + "=" + value + eol
}
