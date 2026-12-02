package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

// core_v16 adds provider metadata to hosts for DigitalOcean provisioning.
func init() {
	migrations.Register(func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("hosts")
		if err != nil {
			return fmt.Errorf("find hosts collection: %w", err)
		}

		if col.Fields.GetByName("provider") == nil {
			col.Fields.Add(&core.TextField{
				Name: "provider",
				Max:  100,
			})
		}
		if col.Fields.GetByName("provider_host_id") == nil {
			col.Fields.Add(&core.TextField{
				Name: "provider_host_id",
				Max:  255,
			})
		}
		if col.Fields.GetByName("region") == nil {
			col.Fields.Add(&core.TextField{
				Name: "region",
				Max:  100,
			})
		}
		if col.Fields.GetByName("provider_size") == nil {
			col.Fields.Add(&core.TextField{
				Name: "provider_size",
				Max:  100,
			})
		}

		col.AddIndex(
			"uidx_hosts_provider_host_id",
			true,
			"`provider`,`provider_host_id`",
			"`provider` != '' AND `provider_host_id` != ''",
		)

		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save hosts collection with provider fields: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		col, err := txApp.FindCollectionByNameOrId("hosts")
		if err != nil {
			return fmt.Errorf("find hosts collection: %w", err)
		}
		col.RemoveIndex("uidx_hosts_provider_host_id")
		col.Fields.RemoveByName("provider_size")
		col.Fields.RemoveByName("region")
		col.Fields.RemoveByName("provider_host_id")
		col.Fields.RemoveByName("provider")
		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("revert provider fields on hosts: %w", err)
		}
		return nil
	}, "202605140002_provider_hosts.go")
}
