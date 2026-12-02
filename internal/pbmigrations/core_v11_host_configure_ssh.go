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

		if col.Fields.GetByName("configure_ssh") == nil {
			col.Fields.Add(&core.BoolField{
				Name: "configure_ssh",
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

		col.Fields.RemoveByName("configure_ssh")
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save hosts collection: %w", err)
		}

		return nil
	}, "202605080002_host_configure_ssh.go")
}
