package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(app core.App) error {
		col, err := app.FindCollectionByNameOrId("hosts")
		if err != nil {
			return err
		}
		field := col.Fields.GetByName("setup_mode").(*core.SelectField)
		for _, value := range field.Values {
			if value == "bootstrap_rootless" {
				return app.Save(col)
			}
		}
		field.Values = append(field.Values, "bootstrap_rootless")
		return app.Save(col)
	}, func(app core.App) error {
		count, err := app.CountRecords("hosts", dbx.NewExp("setup_mode='bootstrap_rootless'"))
		if err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("cannot remove bootstrap rootless setup mode while bootstrap hosts exist")
		}
		col, err := app.FindCollectionByNameOrId("hosts")
		if err != nil {
			return err
		}
		field := col.Fields.GetByName("setup_mode").(*core.SelectField)
		values := make([]string, 0, len(field.Values))
		for _, value := range field.Values {
			if value != "bootstrap_rootless" {
				values = append(values, value)
			}
		}
		field.Values = values
		return app.Save(col)
	}, "202612070001_bootstrap_rootless.go")
}
