package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// dbPath returns $THEMA_DB, or $XDG_DATA_HOME/thema/thema.db, or ~/.local/share/thema/thema.db.
func dbPath() (string, error) {
	if p := os.Getenv("THEMA_DB"); p != "" {
		return p, nil
	}
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "thema", "thema.db"), nil
}

func main() {
	path, err := dbPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "thema: %v\n", err)
		os.Exit(1)
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, path))
}
