// Command warpdock drives a Warpdock panel from a terminal, CI or an AI assistant, with an API key.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/BioHazard786/warpdock/engine/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
