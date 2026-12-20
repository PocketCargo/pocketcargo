package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
	"github.com/pocketcargo/pocketcargo/internal/domain"
)

func init() {
	migrations.Register(func(app core.App) error {
		records, err := app.FindAllRecords("instances")
		if err != nil {
			return err
		}
		for _, record := range records {
			if record == nil {
				continue
			}
			if record.GetString("retention_state") != string(domain.RetentionStateDeleted) &&
				record.GetString("status") != string(domain.InstanceStatusDeleted) {
				continue
			}
			name := record.GetString("name")
			renamed := domain.DeletedInstanceName(name, record.Id)
			if renamed == name {
				continue
			}
			record.Set("name", renamed)
			if err := app.Save(record); err != nil {
				return fmt.Errorf("rename soft-deleted instance %s: %w", record.Id, err)
			}
		}
		return nil
	}, func(app core.App) error {
		return nil
	}, "202612210001_deleted_instance_names.go")
}
