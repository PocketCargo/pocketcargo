// Package imagecatalog stores the owner's deployment choices. Instances copy
// these values at creation so catalog edits never change an existing workload.
package imagecatalog

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketcargo/pocketcargo/internal/defaults"
	"github.com/pocketcargo/pocketcargo/internal/settings"
)

const Collection = "custom_images"

var (
	ErrNotFound    = errors.New("custom image not found")
	ErrDuplicate   = errors.New("this application version already exists")
	repositoryPart = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)
	registryHost   = regexp.MustCompile(`^(?:localhost|[a-z0-9]+(?:[.-][a-z0-9]+)*)(?::[0-9]{1,5})?$`)
	imageTag       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	imageDigest    = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

type Entry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Image   string `json:"image"`
}

type Input struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Image   string `json:"image"`
}

func DefaultImage() string {
	if value := strings.TrimSpace(settings.Get(settings.KeyRuntimeInstanceImage)); value != "" {
		return value
	}
	return defaults.DefaultPocketBaseImage
}

func Validate(input Input) (Input, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Version = strings.TrimSpace(input.Version)
	input.Image = strings.TrimSpace(input.Image)
	for field, value := range map[string]string{"name": input.Name, "version": input.Version} {
		if value == "" || utf8.RuneCountInString(value) > 100 || strings.ContainsFunc(value, unicode.IsControl) {
			return input, fmt.Errorf("%s must contain 1–100 characters without control characters", field)
		}
	}
	if !validReference(input.Image) {
		return input, errors.New("image must be a repository with an explicit tag or sha256 digest, without a URL scheme or credentials")
	}
	return input, nil
}

func validReference(value string) bool {
	if len(value) == 0 || len(value) > 512 {
		return false
	}
	parts := strings.Split(value, "@")
	if len(parts) > 2 || (len(parts) == 2 && !imageDigest.MatchString(parts[1])) {
		return false
	}
	repository := parts[0]
	tagged := false
	if colon := strings.LastIndex(repository, ":"); colon > strings.LastIndex(repository, "/") {
		if !imageTag.MatchString(repository[colon+1:]) {
			return false
		}
		tagged = true
		repository = repository[:colon]
	}
	if !tagged && len(parts) != 2 {
		return false
	}
	segments := strings.Split(repository, "/")
	if len(segments) > 1 && (strings.ContainsAny(segments[0], ".:") || segments[0] == "localhost") {
		if !registryHost.MatchString(segments[0]) {
			return false
		}
		segments = segments[1:]
	}
	for _, segment := range segments {
		if !repositoryPart.MatchString(segment) {
			return false
		}
	}
	return true
}

func List(app core.App, userID string) ([]Entry, error) {
	var records []*core.Record
	if err := app.RecordQuery(Collection).AndWhere(dbx.HashExp{"user": userID}).OrderBy("name ASC", "version ASC").All(&records); err != nil {
		return nil, err
	}
	items := make([]Entry, 0, len(records))
	for _, record := range records {
		items = append(items, fromRecord(record))
	}
	return items, nil
}

func Find(app core.App, userID, id string) (*core.Record, error) {
	record, err := app.FindRecordById(Collection, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if record.GetString("user") != userID {
		return nil, ErrNotFound
	}
	return record, nil
}

// ResolveSelection snapshots a catalog entry, or the current installation default.
func ResolveSelection(app core.App, userID, id string) (Entry, error) {
	if id == "" {
		return Entry{Name: "PocketBase (default)", Image: DefaultImage()}, nil
	}
	record, err := Find(app, userID, id)
	if err != nil {
		return Entry{}, err
	}
	return fromRecord(record), nil
}

func Save(app core.App, userID, id string, input Input) (Entry, error) {
	input, err := Validate(input)
	if err != nil {
		return Entry{}, err
	}
	var saved Entry
	err = app.RunInTransaction(func(tx core.App) error {
		var record *core.Record
		var err error
		if id != "" {
			record, err = Find(tx, userID, id)
		} else {
			var col *core.Collection
			col, err = tx.FindCollectionByNameOrId(Collection)
			if err == nil {
				record = core.NewRecord(col)
			}
		}
		if err != nil {
			return err
		}
		var existing core.Record
		err = tx.RecordQuery(Collection).AndWhere(dbx.HashExp{"user": userID, "name": input.Name, "version": input.Version}).One(&existing)
		if err == nil && existing.Id != id {
			return ErrDuplicate
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		record.Set("user", userID)
		record.Set("name", input.Name)
		record.Set("version", input.Version)
		record.Set("image", input.Image)
		if err := tx.Save(record); err != nil {
			return err
		}
		saved = fromRecord(record)
		return nil
	})
	return saved, err
}

func Delete(app core.App, userID, id string) error {
	record, err := Find(app, userID, id)
	if err != nil {
		return err
	}
	return app.Delete(record)
}

func fromRecord(record *core.Record) Entry {
	return Entry{ID: record.Id, Name: record.GetString("name"), Version: record.GetString("version"), Image: record.GetString("image")}
}
