package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"obrt/internal/boot"
)

var version = "0.3.19"

func main() {
	opts, err := parseFlags(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "obrtd:", err)
		os.Exit(2)
	}
	opts.Version = version

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, opts); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "obrtd:", err)
		os.Exit(1)
	}
}

func parseFlags(args []string) (boot.Options, error) {
	fs := flag.NewFlagSet("obrtd", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	configPath := fs.String("config", "obrt.json", "path to obrt.json")
	openUI := fs.Bool("open-ui", false, "open the WebUI in the default browser after startup")
	logLevel := fs.String("log-level", "", "override log level (debug|info|warn|error)")
	uin := fs.Int64("uin", 0, "bind this QQ account and persist it to the config")
	showVersion := fs.Bool("version", false, "print version and exit")
	// The login page hands out a credential, so it only opens when asked for. It
	// closes itself as soon as the client reports a finished login.
	qrPage := fs.Bool("qr", false, "serve the loopback login page until login completes")
	if err := fs.Parse(args); err != nil {
		return boot.Options{}, err
	}
	if *showVersion {
		fmt.Println("obrtd", version)
		os.Exit(0)
	}
	return boot.Options{ConfigPath: *configPath, OpenUI: *openUI, LogLevel: *logLevel, UIN: *uin, QRPage: *qrPage}, nil
}

