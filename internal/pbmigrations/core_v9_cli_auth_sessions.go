package pbmigrations

import (
	"fmt"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(txApp core.App) error {
		col := core.NewBaseCollection("cli_auth_sessions")

		col.Fields.Add(&core.TextField{
			Name:     "device_code_hash",
			Required: true,
			Max:      255,
		})
		col.Fields.Add(&core.TextField{
			Name:     "user_code_hash",
			Required: true,
			Max:      255,
		})
		col.Fields.Add(&core.SelectField{
			Name:      "status",
			Required:  true,
			Values:    []string{"pending", "approved", "exchanged", "denied", "expired"},
			MaxSelect: 1,
		})
		col.Fields.Add(&core.DateField{
			Name:     "expires_at",
			Required: true,
		})
		col.Fields.Add(&core.NumberField{
			Name:    "poll_interval_seconds",
			OnlyInt: true,
			Min:     float64Ptr(1),
			Max:     float64Ptr(30),
		})
		col.Fields.Add(&core.TextField{
			Name: "approved_by",
			Max:  100,
		})
		col.Fields.Add(&core.DateField{
			Name: "approved_at",
		})
		col.Fields.Add(&core.DateField{
			Name: "exchanged_at",
		})
		col.Fields.Add(&core.TextField{
			Name: "requested_user_agent",
			Max:  1000,
		})
		col.Fields.Add(&core.TextField{
			Name: "requested_ip",
			Max:  255,
		})
		addTimestamps(col)

		col.AddIndex("uidx_cli_auth_sessions_device_code_hash", true, "`device_code_hash`", "")
		col.AddIndex("uidx_cli_auth_sessions_user_code_hash", true, "`user_code_hash`", "")
		col.AddIndex("idx_cli_auth_sessions_status_expires", false, "`status`,`expires_at`", "")
		col.AddIndex("idx_cli_auth_sessions_approved_by", false, "`approved_by`", "`approved_by` != ''")

		if err := txApp.Save(col); err != nil {
			return fmt.Errorf("save cli_auth_sessions collection: %w", err)
		}
		return nil
	}, func(txApp core.App) error {
		if err := deleteCollectionIfExists(txApp, "cli_auth_sessions"); err != nil {
			return fmt.Errorf("delete cli_auth_sessions collection: %w", err)
		}
		return nil
	}, "202604250001_cli_auth_sessions.go")
}
