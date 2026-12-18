package pbmigrations

import (
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(app core.App) error {
		// Direct collection API access stays locked; the authenticated
		// /api/settings/config endpoint validates keys and redacts secrets.
		col := core.NewBaseCollection("app_settings")
		col.Fields.Add(&core.TextField{Name: "key", Required: true, Max: 200})
		col.Fields.Add(&core.TextField{Name: "value", Max: 65535})
		col.Fields.Add(&core.TextField{Name: "secret_value", Hidden: true, Max: 65535})
		col.Fields.Add(&core.BoolField{Name: "is_secret"})
		addTimestamps(col)
		col.AddIndex("uidx_app_settings_key", true, "`key`", "")
		return app.Save(col)
	}, func(app core.App) error {
		return deleteCollectionIfExists(app, "app_settings")
	}, "202612170001_app_settings.go")
}
