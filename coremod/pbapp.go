package coremod

import (
	"github.com/pocketbase/pocketbase"
	"github.com/pocketcargo/pocketcargo/appkit"
	"github.com/pocketcargo/pocketcargo/internal/pbapp"
)

// PocketBase returns the embedded PocketBase instance from a builder
// that has already been through coremod.Install. Useful for edition
// modules (pro, cloud) that need to fetch / save records, register
// PocketBase hooks, etc.
//
// Returns nil, false if coremod.Install hasn't run yet, or if the
// builder isn't carrying a PocketBase runtime (e.g. tests that wire
// the builder by hand).
func PocketBase(builder *appkit.Builder) (*pocketbase.PocketBase, bool) {
	return pbapp.AppFromBuilder(builder)
}
