// Command blowball-api is the standalone api-role service binary: the
// CRUD/history/scheduled-task-management partition on server.port plus the
// SchedulerControlService on the internal gRPC listener. The role is pinned
// — there is no --role flag — and the service runs bare
// (blowball-api -f config.yaml), matching the blowball-scheduler CLI shape;
// seed (user management is an api concern), version and help are the
// subcommand-like words.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	apiserver "github.com/lush/blowball/services/apiserver"
	apiserverrun "github.com/lush/blowball/services/apiserver/internal/run"

	"github.com/lush/blowball/pkg/buildinfo"
)

func main() {
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "seed":
			if err := apiserver.RunSeed("blowball-api", args[1:]); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				os.Exit(1)
			}
			return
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
		if err := apiserverrun.Serve(configPath, dataRoot); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	}
}

// parseServeArgs parses the bare-run flags. A bare non-flag word (or an
// unknown flag such as --role) is an error so a mistyped invocation exits
// non-zero instead of starting a misconfigured service.
func parseServeArgs(args []string) (string, string, error) {
	fs := flag.NewFlagSet("blowball-api", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	configPath := fs.String("config", "config.yaml", "path to the api service's config.yaml")
	fs.StringVar(configPath, "f", "config.yaml", "shorthand for --config")
	dataDir := fs.String("data-dir", ".", "runtime data root (holds data/, logs/, skills/)")
	fs.StringVar(dataDir, "d", ".", "shorthand for --data-dir")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	if fs.NArg() > 0 {
		return "", "", fmt.Errorf("unknown argument %q (blowball-api runs bare; serve is not a subcommand — see blowball-api -h)", fs.Arg(0))
	}
	return *configPath, *dataDir, nil
}

func usage() {
	fmt.Fprint(os.Stderr, `blowball-api is the standalone api-role service of the blowball backend.

Usage:
  blowball-api [flags]          Run the api-role HTTP server (bare; no serve subcommand)
  blowball-api seed [flags]     Create a user with a bcrypt-hashed password
  blowball-api version          Print build version

Flags:
  -f, --config    path to the api service's config.yaml (default "config.yaml")
  -d, --data-dir  runtime data root holding data/, logs/, skills/ (default ".")

The api service serves CRUD/history/scheduled-task-management routes on
server.port. The role is pinned to api; there is no --role flag.

Run "blowball-api -h" or "blowball-api seed -h" for details.
`)
}
