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
		field.Values = append(field.Values, "provider_rootless")
		col.Fields.Add(&core.JSONField{Name: "provider_bootstrap", Hidden: true, MaxSize: 32768})
		return app.Save(col)
	}, func(app core.App) error {
		count, err := app.CountRecords("hosts", dbx.NewExp("setup_mode='provider_rootless'"))
		if err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("cannot remove rootless provider schema while provider hosts exist")
		}
		col, err := app.FindCollectionByNameOrId("hosts")
		if err != nil {
			return err
		}
		col.Fields.GetByName("setup_mode").(*core.SelectField).Values = []string{"legacy", "attach_rootless"}
		col.Fields.RemoveByName("provider_bootstrap")
		return app.Save(col)
	}, "202611140003_provider_rootless.go")
}
