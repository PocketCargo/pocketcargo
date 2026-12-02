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
		col.Fields.Add(&core.JSONField{Name: "runtime_profile", MaxSize: 16384})
		return app.Save(col)
	}, func(app core.App) error {
		col, err := app.FindCollectionByNameOrId("hosts")
		if err != nil {
			return err
		}
		col.Fields.RemoveByName("runtime_profile")
		return app.Save(col)
	}, "202611140001_host_runtime.go")
}
