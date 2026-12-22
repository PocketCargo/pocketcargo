package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

// core_v27 adds "upgrade_agent" to the tasks.type enum. The handler upgrades a
// rootless host's pinned tools image and recreates its backup agent container.
func init() {
	migrations.Register(func(txApp core.App) error {
		tasks, err := txApp.FindCollectionByNameOrId("tasks")
		if err != nil {
			return fmt.Errorf("find tasks collection: %w", err)
		}
		typeField, ok := tasks.Fields.GetByName("type").(*core.SelectField)
		if !ok || typeField == nil {
			return fmt.Errorf("tasks.type field is missing or invalid")
		}
		typeField.Values = append(typeField.Values, "upgrade_agent")
		if err := txApp.Save(tasks); err != nil {
			return fmt.Errorf("save tasks collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		tasks, err := txApp.FindCollectionByNameOrId("tasks")
		if err != nil {
			return fmt.Errorf("find tasks collection: %w", err)
		}
		if typeField, ok := tasks.Fields.GetByName("type").(*core.SelectField); ok && typeField != nil {
			values := make([]string, 0, len(typeField.Values))
			for _, value := range typeField.Values {
				if value != "upgrade_agent" {
					values = append(values, value)
				}
			}
			typeField.Values = values
		}
		if err := txApp.Save(tasks); err != nil {
			return fmt.Errorf("save tasks collection: %w", err)
		}
		return nil
	}, "202612220001_upgrade_agent_task.go")
}
