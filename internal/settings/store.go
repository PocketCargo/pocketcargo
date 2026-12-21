// Package settings stores installation-level configuration in the control
// plane SQLite database. Non-secret values are stored as text; secret values
// are encrypted with the installation master key before they touch the
// database and are never returned by the settings API.
package settings

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/secretcodec"
)

// Collection is the PocketBase collection holding app_settings rows.
const Collection = "app_settings"

const (
	secretPurpose = "settings"

	SourceDatabase    = "database"
	SourceEnvironment = "environment"
	SourceDefault     = "default"
)

var (
	ErrUnknownSetting = errors.New("unknown setting")
	ErrInvalidValue   = errors.New("invalid setting value")
)

// Field is the safe, API-facing view of a setting. Secret values are never
// included in Value; callers only learn whether one is configured.
type Field struct {
	Key         string   `json:"key"`
	Group       string   `json:"group"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Kind        Kind     `json:"kind"`
	Secret      bool     `json:"secret"`
	Value       string   `json:"value,omitempty"`
	Configured  bool     `json:"configured"`
	Source      string   `json:"source"`
	Options     []string `json:"options,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Default     string   `json:"default,omitempty"`
}

// UpdateInput accepts partial updates. Keys absent from Values and Clear are
// left unchanged; Clear resets a key to an explicitly empty database value so
// legacy environment fallback does not silently reappear.
type UpdateInput struct {
	Values map[string]string `json:"values"`
	Clear  []string          `json:"clear"`
}

var state struct {
	mu      sync.RWMutex
	app     core.App
	values  map[string]string
	sources map[string]string
}

// Refresh imports legacy environment values that are not yet in the database,
// then loads a fresh in-memory snapshot for runtime callers.
func Refresh(app core.App) error {
	if app == nil {
		return errors.New("settings: app is required")
	}
	if _, err := ImportEnv(app); err != nil {
		return err
	}
	return Bind(app)
}

// Bind loads all settings from the database into the process snapshot used by
// runtime helpers. Environment values are used only when a key has no row.
func Bind(app core.App) error {
	if app == nil {
		return errors.New("settings: app is required")
	}
	values, fields, err := resolve(app)
	if err != nil {
		return err
	}
	sources := make(map[string]string, len(fields))
	for _, field := range fields {
		sources[field.Key] = field.Source
	}
	state.mu.Lock()
	state.app = app
	state.values = values
	state.sources = sources
	state.mu.Unlock()
	return nil
}

// Unbind clears the runtime snapshot if it belongs to app.
func Unbind(app core.App) {
	state.mu.Lock()
	if state.app == app {
		state.app = nil
		state.values = nil
		state.sources = nil
	}
	state.mu.Unlock()
}

// ImportEnv copies legacy environment values for known settings into the
// database when no row exists. Existing database rows always win.
func ImportEnv(app core.App) (int, error) {
	if app == nil {
		return 0, errors.New("settings: app is required")
	}
	codec := secretcodec.FromEnvironment()
	existing, err := existingKeys(app)
	if err != nil {
		return 0, err
	}

	type pending struct {
		def   Definition
		value string
	}
	var imports []pending
	for _, def := range allDefinitions() {
		if existing[def.Key] {
			continue
		}
		value, ok := lookupEnv(def)
		if !ok || value == "" {
			continue
		}
		imports = append(imports, pending{def: def, value: value})
	}
	if len(imports) == 0 {
		return 0, nil
	}

	err = app.RunInTransaction(func(tx core.App) error {
		col, err := tx.FindCollectionByNameOrId(Collection)
		if err != nil {
			return err
		}
		for _, item := range imports {
			record := core.NewRecord(col)
			if err := writeRecord(record, item.def, item.value, codec); err != nil {
				return fmt.Errorf("import %s from environment: %w", item.def.Key, err)
			}
			if err := tx.Save(record); err != nil {
				return fmt.Errorf("save imported setting %s: %w", item.def.Key, err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	_ = existing
	return len(imports), nil
}

// List returns every known setting with secrets redacted.
func List(app core.App) ([]Field, error) {
	if app == nil {
		return nil, errors.New("settings: app is required")
	}
	_, fields, err := resolve(app)
	if err != nil {
		return nil, err
	}
	return fields, nil
}

// Update validates and persists changes, refreshes the runtime snapshot, and
// returns the updated redacted fields.
func Update(app core.App, input UpdateInput) ([]Field, error) {
	if app == nil {
		return nil, errors.New("settings: app is required")
	}
	plan := make(map[string]string, len(input.Values)+len(input.Clear))
	for _, key := range input.Clear {
		key = strings.TrimSpace(key)
		if _, ok := lookup(key); !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnknownSetting, key)
		}
		if _, exists := plan[key]; exists {
			return nil, fmt.Errorf("setting %s appears more than once", key)
		}
		plan[key] = ""
	}
	for key, raw := range input.Values {
		key = strings.TrimSpace(key)
		def, ok := lookup(key)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnknownSetting, key)
		}
		if _, exists := plan[key]; exists {
			return nil, fmt.Errorf("setting %s appears more than once", key)
		}
		value, err := normalize(def, raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrInvalidValue, key, err)
		}
		plan[key] = value
	}
	if len(plan) == 0 {
		return List(app)
	}
	// Changing the backup-agent HMAC secret keeps the previous value accepted
	// unless the caller explicitly provides or clears the previous key. This
	// lets agents roll over gradually without the operator re-entering the old
	// (write-only) secret.
	if current, ok := plan[KeyBackupHMACSecret]; ok && current != "" {
		if _, explicitPrevious := plan[KeyBackupHMACSecretPrevious]; !explicitPrevious {
			previous := strings.TrimSpace(Get(KeyBackupHMACSecret))
			if previous != "" && previous != current {
				plan[KeyBackupHMACSecretPrevious] = previous
			}
		}
	}

	codec := secretcodec.FromEnvironment()
	keys := make([]string, 0, len(plan))
	for key := range plan {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	err := app.RunInTransaction(func(tx core.App) error {
		col, err := tx.FindCollectionByNameOrId(Collection)
		if err != nil {
			return err
		}
		for _, key := range keys {
			def, _ := lookup(key)
			record, err := findRecord(tx, key)
			if errors.Is(err, sql.ErrNoRows) {
				record = core.NewRecord(col)
			} else if err != nil {
				return err
			}
			if err := writeRecord(record, def, plan[key], codec); err != nil {
				return fmt.Errorf("encrypt/save setting %s: %w", key, err)
			}
			if err := tx.Save(record); err != nil {
				return fmt.Errorf("save setting %s: %w", key, err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := Bind(app); err != nil {
		return nil, err
	}
	return List(app)
}

// Get returns the resolved value for key (database row, then legacy env, then
// registry default). It is safe to call before Bind is established.
func Get(key string) string {
	def, ok := lookup(key)
	if !ok {
		return ""
	}
	state.mu.RLock()
	bound := state.app != nil
	value, found := state.values[key]
	source := state.sources[key]
	state.mu.RUnlock()
	if bound && found && source == SourceDatabase {
		return value
	}
	// Values that came from the environment or registry default are
	// re-evaluated so runtime env overrides (and tests) remain live until a
	// database row explicitly owns the key.
	if value, ok := lookupEnv(def); ok {
		return value
	}
	return def.Default
}

// Bool returns a boolean setting; unset or invalid values return false.
func Bool(key string) bool {
	value := strings.ToLower(strings.TrimSpace(Get(key)))
	switch value {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// Int returns an integer setting; unset or invalid values return 0.
func Int(key string) int {
	value := strings.TrimSpace(Get(key))
	if value == "" {
		return 0
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return parsed
}

// ProviderToken resolves a provider API token from settings, or from the
// provider-specific environment variable for providers without a registry key.
func ProviderToken(provider string) string {
	if key, ok := providerTokenKey(provider); ok {
		return strings.TrimSpace(Get(key))
	}
	upper := strings.ToUpper(strings.TrimSpace(provider))
	if value := strings.TrimSpace(os.Getenv("POCKETCARGO_" + upper + "_TOKEN")); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("POCKETCARGO_PRO_" + upper + "_TOKEN"))
}

func resolve(app core.App) (map[string]string, []Field, error) {
	records := []*core.Record{}
	if err := app.RecordQuery(Collection).All(&records); err != nil {
		return nil, nil, fmt.Errorf("load settings: %w", err)
	}
	byKey := make(map[string]*core.Record, len(records))
	for _, record := range records {
		if record == nil {
			continue
		}
		if key := strings.TrimSpace(record.GetString("key")); key != "" {
			byKey[key] = record
		}
	}

	codec := secretcodec.FromEnvironment()
	values := make(map[string]string, len(definitions))
	fields := make([]Field, 0, len(definitions))
	for _, def := range definitions {
		var (
			value      string
			source     string
			configured bool
		)
		if record, ok := byKey[def.Key]; ok {
			source = SourceDatabase
			if def.Kind == KindSecret {
				ciphertext := record.GetString("secret_value")
				if ciphertext != "" {
					plaintext, err := codec.DecryptFor(secretPurpose, def.Key, ciphertext)
					if err != nil {
						return nil, nil, fmt.Errorf("decrypt setting %s: %w", def.Key, err)
					}
					value = plaintext
				}
			} else {
				value = record.GetString("value")
			}
			configured = value != ""
		} else if envValue, ok := lookupEnv(def); ok {
			value = envValue
			source = SourceEnvironment
			configured = value != ""
		} else {
			value = def.Default
			source = SourceDefault
			configured = value != ""
		}
		values[def.Key] = value
		fields = append(fields, fieldFrom(def, value, source, configured))
	}
	return values, fields, nil
}

func fieldFrom(def Definition, value, source string, configured bool) Field {
	field := Field{
		Key:         def.Key,
		Group:       def.Group,
		Label:       def.Label,
		Description: def.Description,
		Kind:        def.Kind,
		Secret:      def.Kind == KindSecret,
		Configured:  configured,
		Source:      source,
		Options:     append([]string(nil), def.Options...),
		Placeholder: def.Placeholder,
	}
	if !field.Secret {
		field.Value = value
		field.Default = def.Default
	}
	return field
}

func existingKeys(app core.App) (map[string]bool, error) {
	records := []*core.Record{}
	if err := app.RecordQuery(Collection).All(&records); err != nil {
		return nil, fmt.Errorf("load existing settings: %w", err)
	}
	keys := make(map[string]bool, len(records))
	for _, record := range records {
		if record != nil {
			keys[strings.TrimSpace(record.GetString("key"))] = true
		}
	}
	return keys, nil
}

func findRecord(app core.App, key string) (*core.Record, error) {
	record := &core.Record{}
	err := app.RecordQuery(Collection).AndWhere(dbx.HashExp{"key": key}).One(record)
	if err != nil {
		return nil, err
	}
	return record, nil
}

func writeRecord(record *core.Record, def Definition, value string, codec *secretcodec.Codec) error {
	record.Set("key", def.Key)
	record.Set("is_secret", def.Kind == KindSecret)
	if def.Kind == KindSecret {
		record.Set("value", "")
		if strings.TrimSpace(value) == "" {
			record.Set("secret_value", "")
			return nil
		}
		encrypted, err := codec.EncryptFor(secretPurpose, def.Key, value)
		if err != nil {
			return err
		}
		record.Set("secret_value", encrypted)
		return nil
	}
	record.Set("value", value)
	record.Set("secret_value", "")
	return nil
}

func lookupEnv(def Definition) (string, bool) {
	for _, name := range def.Env {
		raw, ok := os.LookupEnv(name)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		value, err := normalize(def, trimmed)
		if err != nil {
			continue
		}
		return value, true
	}
	return "", false
}

func normalize(def Definition, raw string) (string, error) {
	value := strings.TrimSpace(raw)
	switch def.Kind {
	case KindSecret:
		return value, nil
	case KindBool:
		if value == "" {
			return "", nil
		}
		switch strings.ToLower(value) {
		case "1", "true", "yes", "on":
			return "true", nil
		case "0", "false", "no", "off":
			return "false", nil
		default:
			return "", errors.New("expected true or false")
		}
	case KindInt:
		if value == "" {
			return "", nil
		}
		parsed, err := strconv.Atoi(value)
		if err != nil {
			return "", errors.New("expected an integer")
		}
		if parsed < 0 {
			return "", errors.New("must be zero or greater")
		}
		return strconv.Itoa(parsed), nil
	case KindSelect:
		value = strings.ToLower(value)
		if value == "" {
			return "", nil
		}
		for _, option := range def.Options {
			if value == option {
				return value, nil
			}
		}
		return "", fmt.Errorf("expected one of %s", strings.Join(def.Options, ", "))
	case KindTextArea:
		lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line != "" {
				out = append(out, line)
			}
		}
		return strings.Join(out, "\n"), nil
	default:
		return value, nil
	}
}
