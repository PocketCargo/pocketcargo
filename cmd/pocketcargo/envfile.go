package main

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/pocketbase/pocketbase/core"
)

const defaultEnvFilePath = "./.env"

func loadStartupEnvFile() error {
	path := resolveStartupEnvFilePath()
	values, err := loadEnvFile(path)
	if err != nil {
		return err
	}
	for key, value := range values {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("set env %s: %w", key, err)
		}
	}
	return nil
}

func resolveStartupEnvFilePath() string {
	if custom := strings.TrimSpace(os.Getenv("POCKETCARGO_ENV_FILE")); custom != "" {
		return custom
	}
	return defaultEnvFilePath
}

func resolveCommandEnvFile(app core.App, explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	if custom := strings.TrimSpace(os.Getenv("POCKETCARGO_ENV_FILE")); custom != "" {
		return custom
	}
	return defaultEnvFilePath
}

func loadEnvFile(path string) (map[string]string, error) {
	values := map[string]string{}
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return values, nil
		}
		return nil, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		value = strings.TrimSpace(value)
		if unquoted, err := strconv.Unquote(value); err == nil {
			value = unquoted
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

func saveEnvFile(path string, values map[string]string) error {
	dir := "."
	if lastSlash := strings.LastIndex(path, "/"); lastSlash >= 0 {
		dir = path[:lastSlash]
	}
	if strings.TrimSpace(dir) != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	keys := make([]string, 0, len(values))
	for key, value := range values {
		if strings.TrimSpace(key) == "" {
			continue
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)

	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, fmt.Sprintf("%s=%s", key, strconv.Quote(values[key])))
	}
	content := strings.Join(lines, "\n")
	if content != "" {
		content += "\n"
	}

	return os.WriteFile(path, []byte(content), 0o600)
}
