package main

// relay version: which build is this?

import (
	"fmt"
	"runtime/debug"
)

// version is set by the release build (-ldflags "-X main.version=v1.2.3").
// Builds from `go install ...@v1.2.3` get it from the module info instead.
var version = ""

// buildVersion reports the most specific version available.
func buildVersion() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	rev, dirty := "", false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "devel"
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if dirty {
		rev += "-dirty"
	}
	return "devel+" + rev
}

func cmdVersion() error {
	_, err := fmt.Println("relay", buildVersion())
	return err
}
