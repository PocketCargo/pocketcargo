package appkit

import (
	"sync"
	"testing"
)

func TestCapabilityRegisterThenQuery(t *testing.T) {
	b := NewBuilder(Config{AppName: "test", Edition: "test"})

	if b.IsCapabilityEnabled("multi_host") {
		t.Fatalf("expected unknown capability to default false")
	}

	b.RegisterCapability("multi_host", true)
	if !b.IsCapabilityEnabled("multi_host") {
		t.Fatalf("expected multi_host=true after RegisterCapability")
	}

	b.RegisterCapability("multi_host", false)
	if b.IsCapabilityEnabled("multi_host") {
		t.Fatalf("expected RegisterCapability to be idempotent and able to flip back")
	}
}

func TestCapabilitySetAtRuntimeIsLive(t *testing.T) {
	b := NewBuilder(Config{AppName: "test", Edition: "core"})
	b.RegisterCapability("multi_host", false)
	app := b.Build()

	// App is built; flipping capability on the builder should be visible
	// through both the builder and the previously-built App, mirroring how
	// a license validator goroutine would mutate capabilities while an
	// HTTP handler holds an *App reference.
	b.SetCapability("multi_host", true)

	if !b.IsCapabilityEnabled("multi_host") {
		t.Fatalf("builder didn't observe SetCapability")
	}
	if !app.IsCapabilityEnabled("multi_host") {
		t.Fatalf("app didn't observe SetCapability (snapshot leaked into App)")
	}

	// Capabilities() reflects the new value too.
	snap := app.Capabilities()
	if !snap.Capabilities["multi_host"] {
		t.Fatalf("snapshot doesn't include the new value")
	}
}

func TestCapabilityConcurrentReadWrite(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})
	b.RegisterCapability("multi_host", false)

	const writers = 8
	const readers = 32
	const iterations = 1000

	var wg sync.WaitGroup

	// Writers flip the capability back and forth.
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				b.SetCapability("multi_host", (seed+j)%2 == 0)
			}
		}(i)
	}

	// Readers continuously query.
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				_ = b.IsCapabilityEnabled("multi_host")
				_ = b.Capabilities()
			}
		}()
	}

	wg.Wait()
	// Test passes if -race doesn't flag a data race. The final value is
	// non-deterministic; we just confirm reads are stable.
}

func TestCapabilityEmptyNameIsIgnored(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})
	b.RegisterCapability("", true)
	b.SetCapability("", true)
	if b.IsCapabilityEnabled("") {
		t.Fatalf("empty capability name should never report enabled")
	}
}

func TestCapabilityUnknownNameReportsFalse(t *testing.T) {
	b := NewBuilder(Config{AppName: "test"})
	if b.IsCapabilityEnabled("not_registered") {
		t.Fatalf("unknown capability must default false (fail-closed)")
	}
}
