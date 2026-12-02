package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("hosts")
		if err != nil {
			return fmt.Errorf("find hosts collection: %w", err)
		}

		if col.Fields.GetByName("host_key_fingerprint") == nil {
			col.Fields.Add(&core.TextField{
				Name: "host_key_fingerprint",
				Max:  128,
			})
		}

		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save hosts collection: %w", err)
		}

		return nil
	}, func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("hosts")
		if err != nil {
			return fmt.Errorf("find hosts collection: %w", err)
		}

		col.Fields.RemoveByName("host_key_fingerprint")
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save hosts collection: %w", err)
		}

		return nil
	}, "202605080001_host_key_fingerprint.go")
}
