package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"research-agent/internal/ccswitch"
)

const version = "provena-cc-switch v1.2.0"

func main() {
	if len(os.Args) >= 2 && (os.Args[1] == "--version" || os.Args[1] == "-v" || os.Args[1] == "version") {
		fmt.Println(version)
		return
	}
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	sub := os.Args[1]
	fs := flag.NewFlagSet(sub, flag.ExitOnError)
	dbPath := fs.String("db", filepath.Join("data", "cc-switch", ccswitch.DefaultDatabaseFilename), "path to bundled cc-switch.db")
	hostHome := fs.String("home", "", "override host user home directory")
	hostDB := fs.String("host-db", "", "override host ~/.cc-switch/cc-switch.db path")
	appType := fs.String("app", "", "filter or target app type (claude | codex)")
	profileID := fs.String("id", "", "target profile id")
	_ = fs.Parse(os.Args[2:])

	mgr, err := ccswitch.Open(ccswitch.Config{
		BundledDBPath: *dbPath,
		HostHomeDir:   *hostHome,
		HostDBPath:    *hostDB,
	})
	if err != nil {
		fail(err)
	}
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	switch sub {
	case "status":
		report, err := mgr.Status(ctx)
		if err != nil {
			fail(err)
		}
		writeJSON(report)
	case "list":
		items, err := mgr.ListProfiles(ctx, *appType)
		if err != nil {
			fail(err)
		}
		writeJSON(items)
	case "import-host":
		res, err := mgr.ImportHostProfiles(ctx)
		if err != nil {
			fail(err)
		}
		writeJSON(res)
	case "probe":
		res, err := mgr.ProbeProfile(ctx, *appType, *profileID)
		if err != nil {
			fail(err)
		}
		writeJSON(res)
	case "activate-host":
		res, err := mgr.ActivateHostDefault(ctx, *appType, *profileID)
		if err != nil {
			fail(err)
		}
		writeJSON(res)
	default:
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, "Usage: cc-switch <status|list|import-host|probe|activate-host|--version> [flags]")
}

func writeJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "cc-switch error: %v\n", err)
	os.Exit(1)
}
