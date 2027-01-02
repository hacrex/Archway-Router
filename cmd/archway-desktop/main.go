// archway-desktop starts the browser-hosted Archway workspace preview.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/example/archway/internal/workspace"
)

func main() {
	gateway := flag.String("gateway", "http://127.0.0.1:8787", "existing loopback Archway gateway")
	port := flag.Int("port", 0, "loopback workspace port (0 chooses a free port)")
	history := flag.String("history-file", "", "opt-in encrypted history file (use a private directory)")
	parentStdin := flag.Bool("parent-stdin", false, "stop when owning desktop process closes stdin")
	flag.Parse()
	if err := run(*gateway, *port, *history, *parentStdin); err != nil {
		fmt.Fprintln(os.Stderr, "archway-desktop:", err)
		os.Exit(1)
	}
}

func run(gateway string, port int, history string, parentStdin bool) error {
	if port < 0 || port > 65535 {
		return errors.New("invalid workspace port")
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer listener.Close()
	token := ""
	if history != "" {
		var secret [32]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return err
		}
		token = hex.EncodeToString(secret[:])
	}
	handler, err := workspace.NewWithHistory(gateway, listener.Addr().String(), history, token)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if parentStdin {
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); stop() }()
	}
	server.BaseContext = func(net.Listener) context.Context { return ctx }
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	suffix := ""
	if token != "" {
		suffix = "#history=" + token
	}
	fmt.Printf("Archway AI workspace: http://%s%s\n", listener.Addr(), suffix)
	fmt.Println("Open the address in your browser. Keep the existing Archway gateway running.")
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
