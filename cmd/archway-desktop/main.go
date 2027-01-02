// archway-desktop starts the browser-hosted Archway workspace preview.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/example/archway/internal/workspace"
)

func main() {
	gateway := flag.String("gateway", "http://127.0.0.1:8787", "existing loopback Archway gateway")
	port := flag.Int("port", 0, "loopback workspace port (0 chooses a free port)")
	flag.Parse()
	if err := run(*gateway, *port); err != nil {
		fmt.Fprintln(os.Stderr, "archway-desktop:", err)
		os.Exit(1)
	}
}

func run(gateway string, port int) error {
	if port < 0 || port > 65535 {
		return errors.New("invalid workspace port")
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer listener.Close()
	handler, err := workspace.New(gateway, listener.Addr().String())
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	server.BaseContext = func(net.Listener) context.Context { return ctx }
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	fmt.Printf("Archway AI workspace: http://%s\n", listener.Addr())
	fmt.Println("Open the address in your browser. Keep the existing Archway gateway running.")
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
