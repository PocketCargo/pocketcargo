package pbmigrations

import (
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

func init() {
	migrations.Register(func(app core.App) error {
		col, err := app.FindCollectionByNameOrId("instances")
		if err != nil {
			return err
		}
		col.Fields.Add(&core.TextField{Name: "default_domain", Max: 253})
		col.Fields.Add(&core.BoolField{Name: "domain_dns_managed"})
		col.Fields.Add(&core.SelectField{Name: "domain_cert_mode", Values: []string{"auto", "http01", "dns01", "origin"}, MaxSelect: 1})
		col.Fields.Add(&core.TextField{Name: "domain_tls_cert", Hidden: true, Max: 65535})
		col.Fields.Add(&core.TextField{Name: "domain_tls_key", Hidden: true, Max: 65535})
		return app.Save(col)
	}, func(app core.App) error {
		col, err := app.FindCollectionByNameOrId("instances")
		if err != nil {
			return err
		}
		for _, name := range []string{"default_domain", "domain_dns_managed", "domain_cert_mode", "domain_tls_cert", "domain_tls_key"} {
			col.Fields.RemoveByName(name)
		}
		return app.Save(col)
	}, "202612180001_instance_ingress.go")
}
