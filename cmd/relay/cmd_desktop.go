//go:build desktop

package main

// relay desktop: the control panel in a native window. It runs the same
// server as relay serve on a random loopback port, with a fresh token, and
// points a system webview (WebKit on macOS and Linux, WebView2 on Windows)
// at it. Closing the window stops the line; work in progress runs again next time.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"net"
	"runtime"

	webview "github.com/webview/webview_go"
)

// GUI toolkits must run on the process's main thread. init runs on it, and
// locking here keeps the main goroutine (and so cmdDesktop) there.
func init() { runtime.LockOSThread() }

func cmdDesktop(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("desktop", flag.ExitOnError)
	cfgPath := fs.String("c", "relay.json", "config file")
	dir := fs.String("C", ".", "repository")
	_ = fs.Parse(args)

	f, err := openFactory(ctx, *cfgPath, *dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Store.Close() }()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)
	url := "http://" + ln.Addr().String() + "/#token=" + token

	sctx, stop := context.WithCancel(ctx)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- servePanel(sctx, f, ln, token, url, false) }()

	w := webview.New(false)
	defer w.Destroy()
	w.SetTitle("relay factory")
	w.SetSize(1440, 900, webview.HintNone)
	w.Navigate(url)
	go func() {
		<-ctx.Done() // Ctrl-C in the terminal closes the window too
		w.Dispatch(w.Terminate)
	}()
	w.Run()
	stop()
	return <-errc
}
