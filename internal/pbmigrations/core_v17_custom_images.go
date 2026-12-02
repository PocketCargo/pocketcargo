package pbmigrations

import (
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(app core.App) error {
		// Collection API access stays locked; the settings API scopes every
		// operation to the authenticated owner.
		col := core.NewBaseCollection("custom_images")
		for _, field := range []struct {
			name string
			max  int
		}{{"user", 100}, {"name", 100}, {"version", 100}, {"image", 512}} {
			col.Fields.Add(&core.TextField{Name: field.name, Required: true, Max: field.max})
		}
		addTimestamps(col)
		col.AddIndex("uidx_custom_images_user_name_version", true, "`user`,`name`,`version`", "")
		if err := app.Save(col); err != nil {
			return err
		}
		instances, err := app.FindCollectionByNameOrId("instances")
		if err != nil {
			return err
		}
		for _, field := range []struct {
			name string
			max  int
		}{{"image", 512}, {"image_name", 100}, {"image_version", 100}} {
			instances.Fields.Add(&core.TextField{Name: field.name, Max: field.max})
		}
		return app.Save(instances)
	}, func(app core.App) error {
		instances, err := app.FindCollectionByNameOrId("instances")
		if err != nil {
			return err
		}
		for _, name := range []string{"image", "image_name", "image_version"} {
			instances.Fields.RemoveByName(name)
		}
		if err := app.Save(instances); err != nil {
			return err
		}
		return deleteCollectionIfExists(app, "custom_images")
	}, "202611040001_custom_images.go")
}
