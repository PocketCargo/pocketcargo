package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("instances")
		if err != nil {
			return fmt.Errorf("find instances collection: %w", err)
		}

		col.AddIndex("uidx_instances_group_host_port", true, "`group`,`host_port`", "`host_port` > 0")
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save instances collection index uidx_instances_group_host_port: %w", err)
		}

		return nil
	}, func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("instances")
		if err != nil {
			return fmt.Errorf("find instances collection: %w", err)
		}

		col.RemoveIndex("uidx_instances_group_host_port")
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("remove instances collection index uidx_instances_group_host_port: %w", err)
		}

		return nil
	}, "202604150002_instance_host_port_index.go")
}
