// releasecheck validates generated install manifests with the same parser used
// by host init. It is a CI helper, not a distributed product command.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/pocketcargo/pocketcargo/internal/releaseassets"
)

func main() {
	var source, version string
	flag.StringVar(&source, "manifest", "", "Generated installation manifest")
	flag.StringVar(&version, "release", "", "Expected release version")
	flag.Parse()
	if source == "" {
		fmt.Fprintln(os.Stderr, "--manifest is required")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	manifest, err := (releaseassets.Options{Version: version, ManifestSource: source}).Read(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("Valid install manifest: %s %s/%s %s\n", manifest.Release, manifest.OS, manifest.Architecture, manifest.ToolsImage)
}
