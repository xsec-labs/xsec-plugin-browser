// Command browser-mcp is the packaged official browser MCP sidecar. It serves MCP over stdio and drives Chrome and the
// packed Playwright bridge. In hosted mode the Desktop Host authorizes every call; standalone mode runs without a Host.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	mcpsdk "github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/mcpsdk"

	"github.com/xsec-labs/xsec-plugin-browser/sidecar/internal/browser"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	selected, err := modeArgument(args)
	if err != nil {
		return err
	}
	cfg, err := browser.LoadRuntimeConfig(selected, os.LookupEnv)
	if err != nil {
		return err
	}
	server, err := browser.NewServer(cfg)
	if err != nil {
		return err
	}
	defer server.Close()
	fmt.Fprintf(os.Stderr, "browser_mcp.started mode=%s\n", cfg.Mode.Name())
	// SIGINT and SIGTERM end the MCP session. Returning then runs the deferred Close, which stops Chrome and the bridge.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := server.Run(ctx, &mcpsdk.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// modeArgument reads the only accepted arguments, --mode with a value. The last --mode wins.
func modeArgument(args []string) (string, error) {
	selected := ""
	for i := 0; i < len(args); i++ {
		if args[i] != "--mode" {
			return "", fmt.Errorf("unknown browser-mcp argument: %s", args[i])
		}
		if i+1 >= len(args) {
			return "", errors.New("--mode requires standalone or hosted")
		}
		selected = args[i+1]
		i++
	}
	return selected, nil
}
