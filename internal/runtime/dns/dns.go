package dnsruntime

import "context"

type Upserter interface {
	Enabled() bool
	UpsertARecord(context.Context, string, string) error
}
