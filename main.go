// Scrolljack turns .wabbajack files into readable modding guides.
//
// It runs a small web server on localhost and opens the UI in your browser.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"scrolljack/internal/web"
)

var version = "dev"

func main() {
	addr := flag.String("addr", "127.0.0.1:7878", "address to listen on (loopback only)")
	dataDir := flag.String("data", "", "data directory (default: <user config dir>/scrolljack)")
	noBrowser := flag.Bool("no-browser", false, "don't open the browser on start")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("scrolljack", version)
		return
	}
	if err := run(*addr, *dataDir, !*noBrowser); err != nil {
		log.Printf("error: %v", err)
		if runtime.GOOS == "windows" {
			// Keep the console open long enough to read the error when started by double-click.
			fmt.Println("Press Enter to exit.")
			fmt.Scanln()
		}
		os.Exit(1)
	}
}

func run(addr, dataDir string, openBrowser bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid -addr: %w", err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-addr must be a loopback address; Scrolljack is not meant to be exposed on a network")
	}

	if dataDir == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		dataDir = filepath.Join(cfg, "scrolljack")
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// Already running? Just bring it up in the browser.
		if isScrolljack(addr) {
			log.Printf("Scrolljack is already running at http://%s", addr)
			if openBrowser {
				return browse("http://" + addr)
			}
			return nil
		}
		// Port taken by something else: pick a free one.
		ln, err = net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			return err
		}
	}
	addr = ln.Addr().String()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	srv, err := web.New(dataDir, stop)
	if err != nil {
		ln.Close()
		return err
	}
	defer srv.Close()

	httpSrv := &http.Server{
		Handler:           srv.Handler(addr),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		httpSrv.Shutdown(shutdownCtx)
	}()

	url := "http://" + addr
	log.Printf("Scrolljack %s running at %s (data: %s)", version, url, dataDir)
	log.Printf("Close this window or press Ctrl+C to stop.")
	if openBrowser {
		if err := browse(url); err != nil {
			log.Printf("Could not open a browser (%v); open %s manually.", err, url)
		}
	}

	if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Printf("Stopped.")
	return nil
}

func isScrolljack(addr string) bool {
	client := http.Client{Timeout: time.Second}
	res, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return false
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64))
	return strings.TrimSpace(string(body)) == "scrolljack"
}

func browse(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
