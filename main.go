package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"ofam.dev/oden"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := newCLI(os.Args[1:]).Run(ctx)
	stop()
	os.Exit(oden.Report(os.Stderr, "o-sqlite", err))
}
