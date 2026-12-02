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

		if col.Fields.GetByName("ssh_password") == nil {
			col.Fields.Add(&core.TextField{
				Name:   "ssh_password",
				Hidden: true,
				Max:    255,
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

		col.Fields.RemoveByName("ssh_password")
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save hosts collection: %w", err)
		}

		return nil
	}, "202604190003_host_ssh_password.go")
}
