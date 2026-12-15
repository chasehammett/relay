//go:build !desktop

package main

import (
	"context"
	"errors"
)

// The desktop window needs a native webview (cgo), so it lives in its own
// build. This binary only has the browser panel.
func cmdDesktop(context.Context, []string) error {
	return errors.New("this relay was built without the desktop window; use relay serve -open, or build relay-desktop: go build -tags desktop -o relay-desktop ./cmd/relay (see docs/FACTORY.md)")
}
