package pbapp

import (
	"github.com/pocketbase/pocketbase"
	"github.com/pocketcargo/pocketcargo/appkit"
)

const runtimeBuilderKey = "pbapp.runtime"

func registerRuntime(builder *appkit.Builder, runtime *Runtime) {
	builder.SetValue(runtimeBuilderKey, runtime)
}

func RuntimeFromBuilder(builder *appkit.Builder) (*Runtime, bool) {
	if builder == nil {
		return nil, false
	}

	value, ok := builder.Value(runtimeBuilderKey)
	if !ok {
		return nil, false
	}

	runtime, ok := value.(*Runtime)
	return runtime, ok
}

func AppFromBuilder(builder *appkit.Builder) (*pocketbase.PocketBase, bool) {
	runtime, ok := RuntimeFromBuilder(builder)
	if !ok || runtime == nil || runtime.App == nil {
		return nil, false
	}

	return runtime.App, true
}
