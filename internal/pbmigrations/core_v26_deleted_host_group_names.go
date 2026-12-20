package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func init() {
	migrations.Register(func(app core.App) error {
		hosts, err := app.FindAllRecords("hosts")
		if err != nil {
			return err
		}
		for _, host := range hosts {
			if host == nil || host.GetString("status") != string(domain.HostStatusDeleted) {
				continue
			}
			name := host.GetString("name")
			renamed := domain.DeletedResourceName(name, host.Id, "host")
			if renamed == name {
				continue
			}
			host.Set("name", renamed)
			if err := app.Save(host); err != nil {
				return fmt.Errorf("rename deleted host %s: %w", host.Id, err)
			}
		}
		groups, err := app.FindAllRecords("groups")
		if err != nil {
			return err
		}
		for _, group := range groups {
			if group == nil || group.GetString("status") != string(domain.GroupStatusDeleted) {
				continue
			}
			name := group.GetString("name")
			renamed := domain.DeletedResourceName(name, group.Id, "vps")
			if renamed == name {
				continue
			}
			group.Set("name", renamed)
			if err := app.Save(group); err != nil {
				return fmt.Errorf("rename deleted group %s: %w", group.Id, err)
			}
		}
		return nil
	}, func(app core.App) error {
		return nil
	}, "202612210002_deleted_host_group_names.go")
}
