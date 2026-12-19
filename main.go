// Command gohand is the GoHand terminal coding agent.
package main

import (
	"context"
	"embed"
	"os"
	"os/signal"
	"syscall"

	"gohand/internal/cli"
)

//go:embed LICENSE THIRD_PARTY_NOTICES.md
var licenses embed.FS

func run() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	return cli.Run(ctx, os.Args[1:], licenses)
}
func main() { os.Exit(run()) }
