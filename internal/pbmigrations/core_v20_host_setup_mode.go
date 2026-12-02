package pbmigrations

import (
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(app core.App) error {
		col, err := app.FindCollectionByNameOrId("hosts")
		if err != nil {
			return err
		}
		col.Fields.Add(&core.SelectField{Name: "setup_mode", Values: []string{"legacy", "attach_rootless"}, MaxSelect: 1})
		if err = app.Save(col); err != nil {
			return err
		}
		rows, err := app.FindAllRecords("hosts")
		if err != nil {
			return err
		}
		for _, row := range rows {
			row.Set("setup_mode", "legacy")
			if err = app.Save(row); err != nil {
				return err
			}
		}
		return nil
	}, func(app core.App) error {
		col, err := app.FindCollectionByNameOrId("hosts")
		if err != nil {
			return err
		}
		col.Fields.RemoveByName("setup_mode")
		return app.Save(col)
	}, "202611140002_host_setup_mode.go")
}
