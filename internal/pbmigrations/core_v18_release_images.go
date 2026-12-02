package pbmigrations

import (
	"database/sql"
	"errors"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
	"github.com/pocketcargo/pocketcargo/internal/imagecatalog"
)

func init() {
	migrations.Register(func(app core.App) error {
		versions, err := app.FindCollectionByNameOrId("instance_versions")
		if err != nil {
			return err
		}
		for _, field := range []struct {
			name string
			max  int
		}{{"image", 512}, {"image_name", 100}, {"image_version", 100}, {"image_digest", 512}} {
			versions.Fields.Add(&core.TextField{Name: field.name, Max: field.max})
		}
		versions.Fields.Add(&core.BoolField{Name: "recovery_ready"})
		if err := app.Save(versions); err != nil {
			return err
		}
		instances, err := app.FindCollectionByNameOrId("instances")
		if err != nil {
			return err
		}
		instances.Fields.Add(&core.TextField{Name: "image_digest", Max: 512})
		instances.Fields.Add(&core.BoolField{Name: "release_pending"})
		if err := app.Save(instances); err != nil {
			return err
		}
		// Before this migration all releases of an instance shared its image.
		rows, err := app.FindAllRecords("instance_versions")
		if err != nil {
			return err
		}
		for _, row := range rows {
			instance, err := app.FindRecordById("instances", row.GetString("instance"))
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			image := instance.GetString("image")
			if image == "" {
				image = imagecatalog.DefaultImage()
			}
			row.Set("image", image)
			row.Set("image_name", instance.GetString("image_name"))
			row.Set("image_version", instance.GetString("image_version"))
			if err := app.Save(row); err != nil {
				return err
			}
		}
		for _, name := range []string{"db_generations", "storage_snapshots"} {
			col, err := app.FindCollectionByNameOrId(name)
			if err != nil {
				return err
			}
			source := col.Fields.GetByName("source").(*core.SelectField)
			source.Values = append(source.Values, "release")
			if err := app.Save(col); err != nil {
				return err
			}
		}
		return nil
	}, func(app core.App) error {
		for _, name := range []string{"instances", "instance_versions"} {
			col, err := app.FindCollectionByNameOrId(name)
			if err != nil {
				return err
			}
			col.Fields.RemoveByName("image_digest")
			if name == "instances" {
				col.Fields.RemoveByName("release_pending")
			}
			if name == "instance_versions" {
				for _, field := range []string{"image", "image_name", "image_version", "recovery_ready"} {
					col.Fields.RemoveByName(field)
				}
			}
			if err := app.Save(col); err != nil {
				return err
			}
		}
		// Keep the release source enum: retained recovery rows may still use it.
		return nil
	}, "202611040002_release_images.go")
}
