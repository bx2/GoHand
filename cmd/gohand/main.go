// Command gohand is the GoHand terminal coding agent.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"gohand/internal/cli"
)

func run() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	return cli.Run(ctx, os.Args[1:])
}
func main() { os.Exit(run()) }
