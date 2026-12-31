// Command tci-announcer announces TCI radio servers by Bonjour (_tci._tcp) and
// serves a page to choose which ones.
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
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/AC8L/TCIAnnouncer/internal/announce"
	"github.com/AC8L/TCIAnnouncer/internal/config"
	"github.com/AC8L/TCIAnnouncer/internal/target"
	"github.com/AC8L/TCIAnnouncer/internal/web"
)

// version is set by the build: -ldflags "-X main.version=1.2.3".
var version = "dev"

const shutdownTimeout = 2 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// After the first signal, a second one ends the program at once.
	context.AfterFunc(ctx, stop)
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// run is the whole program. It serves until ctx ends and returns the exit code.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("tci-announcer", flag.ContinueOnError)
	flags.SetOutput(stderr)
	listen := flags.String("listen", "127.0.0.1:8737", "`address` of the settings page (0.0.0.0:8737 opens it to the network, without a password)")
	configPath := flags.String("config", "", "settings `file` (default: in your user settings folder)")
	backendName := flags.String("backend", "auto", "how to announce: auto, avahi or builtin")
	noBrowser := flags.Bool("no-browser", false, "do not open the settings page in a browser")
	showVersion := flags.Bool("version", false, "print the version and stop")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	warn := func(format string, a ...any) {
		fmt.Fprintf(stderr, "tci-announcer: "+format+"\n", a...)
	}
	fail := func(code int, format string, a ...any) int {
		warn(format, a...)
		return code
	}
	if flags.NArg() > 0 {
		return fail(2, "unexpected %q: all settings are given as --flags, see --help", flags.Arg(0))
	}
	if *showVersion {
		fmt.Fprintf(stdout, "tci-announcer %s\n", version)
		return 0
	}

	if *configPath == "" {
		path, err := config.DefaultPath()
		if err != nil {
			return fail(1, "%v", err)
		}
		*configPath = path
	}
	store, err := config.Open(*configPath)
	if err != nil {
		return fail(1, "%v", err)
	}

	// Listen before announcing: a second copy must stop without announcing anything.
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		if addressInUse(err) {
			return fail(1, "the address %s is already in use (is the program already running?): stop the other program or choose another address with --listen", *listen)
		}
		return fail(1, "cannot listen on %s, check --listen: %v", *listen, err)
	}
	defer ln.Close()

	backend, err := announce.Select(*backendName)
	if err != nil {
		return fail(1, "cannot announce: %v", err)
	}
	mgr := announce.NewManager(backend)
	mgr.Apply(store.Get().Announcements)

	host, _, _ := net.SplitHostPort(*listen) // Listen accepted it
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "" // only used in suggested names and the printed address
	}
	server := newServer(web.New(store, mgr, web.Options{
		Version:      version,
		Backend:      backend.Name(),
		Hostname:     hostname,
		LoopbackOnly: isLoopback(ln.Addr()),
		ListenHost:   host,
	}).Handler(), stderr)
	served := make(chan error, 1)
	go func() { served <- server.Serve(ln) }()

	url := pageURL(host, hostname, ln.Addr().(*net.TCPAddr).Port)
	fmt.Fprintf(stdout, "TCI Announcer is running. Open %s\n", url)
	if !*noBrowser {
		if err := openBrowser(url); err != nil {
			warn("could not open a browser, open the address above yourself: %v", err)
		}
	}

	code := 0
	select {
	case <-ctx.Done():
	case err := <-served:
		code = fail(1, "the settings page stopped: %v", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		server.Close() // a connection that stayed busy is cut off
	}
	if err := mgr.Close(); err != nil {
		warn("could not withdraw every announcement, the rest expire by themselves: %v", err)
	}
	return code
}

// addressInUse reports whether listening failed because the port is taken.
func addressInUse(err error) bool {
	const windowsAddressInUse = syscall.Errno(10048) // WSAEADDRINUSE
	return errors.Is(err, syscall.EADDRINUSE) ||
		runtime.GOOS == "windows" && errors.Is(err, windowsAddressInUse)
}

// newServer returns the server of the settings page. The timeouts keep idle or
// stalled clients from holding connections for ever.
func newServer(handler http.Handler, stderr io.Writer) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second, // longer than any request takes: when it ends, so does the request
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          log.New(stderr, "tci-announcer: ", 0),
	}
}

// isLoopback reports whether listening on addr reaches this machine only.
func isLoopback(addr net.Addr) bool {
	tcp, ok := addr.(*net.TCPAddr)
	return ok && tcp.IP.IsLoopback()
}

// pageURL is the address to open. Listening on every address, this machine's
// name is the one that also works from another device.
func pageURL(host, hostname string, port int) string {
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "localhost"
		if short := target.ShortHostname(hostname); short != "" {
			host = short + ".local"
		}
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/"
}
