// Command blowball-agent is the standalone agent-role service binary: the
// streaming message endpoint, turn lifecycle, MCP tool list, and the
// ScheduledRuntimeService on the internal gRPC listener, all on
// server.agent_port. The role is pinned — there is no --role flag — and the
// service runs bare (blowball-agent -f config.yaml), matching the
// blowball-scheduler CLI shape; only version/help are subcommand-like words.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	agentrun "github.com/lush/blowball/services/agent/internal/run"

	"github.com/lush/blowball/pkg/buildinfo"
)

func main() {
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "version":
			fmt.Println(buildinfo.VersionString())
			return
		case "-h", "--help", "help":
			usage()
			return
		}
	}

	configPath, dataRoot, err := parseServeArgs(args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		// -h/--help: the flag package already printed usage.
	case err != nil:
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	default:
		if err := agentrun.Serve(configPath, dataRoot); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	}
}

// parseServeArgs parses the bare-run flags. A bare non-flag word (or an
// unknown flag such as --role) is an error so a mistyped invocation exits
// non-zero instead of starting a misconfigured service.
func parseServeArgs(args []string) (string, string, error) {
	fs := flag.NewFlagSet("blowball-agent", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	configPath := fs.String("config", "config.yaml", "path to the agent service's config.yaml")
	fs.StringVar(configPath, "f", "config.yaml", "shorthand for --config")
	dataDir := fs.String("data-dir", ".", "runtime data root (holds data/, logs/, skills/)")
	fs.StringVar(dataDir, "d", ".", "shorthand for --data-dir")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	if fs.NArg() > 0 {
		return "", "", fmt.Errorf("unknown argument %q (blowball-agent runs bare; there is no serve subcommand — see blowball-agent -h)", fs.Arg(0))
	}
	return *configPath, *dataDir, nil
}

func usage() {
	fmt.Fprint(os.Stderr, `blowball-agent is the standalone agent-role service of the blowball backend.

Usage:
  blowball-agent [flags]        Run the agent-role HTTP server (bare; no subcommand)
  blowball-agent version        Print build version

Flags:
  -f, --config    path to the agent service's config.yaml (default "config.yaml")
  -d, --data-dir  runtime data root holding data/, logs/, skills/ (default ".")

The agent service serves the streaming message endpoint, turn lifecycle, and
MCP tool list on server.agent_port, and accepts scheduled executions over the
internal gRPC link. The role is pinned to agent; there is no --role flag.

Run "blowball-agent -h" for flag details.
`)
}
