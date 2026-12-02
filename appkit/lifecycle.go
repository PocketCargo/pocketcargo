package appkit

import "context"

type StartHook func(context.Context) error

type StopHook func(context.Context) error

type namedStartHook struct {
	name string
	fn   StartHook
}

type namedStopHook struct {
	name string
	fn   StopHook
}
