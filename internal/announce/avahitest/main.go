// Command avahitest publishes the services named on its command line through
// avahi-daemon until SIGTERM. It is only for scripts/test-avahi-docker.sh.
//
//	avahitest name=host:port...
package main

import (
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/AC8L/TCIAnnouncer/internal/announce"
	"github.com/AC8L/TCIAnnouncer/internal/target"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) (err error) {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, os.Interrupt)

	b, err := announce.Select("avahi")
	if err != nil {
		return err
	}
	defer func() {
		if cerr := b.Close(); err == nil {
			err = cerr
		}
	}()
	for _, arg := range args {
		svc, err := parse(arg)
		if err != nil {
			return err
		}
		_, err = b.Publish(svc, func(s announce.State) {
			text := ""
			if s.Err != nil {
				text = s.Err.Error()
			}
			fmt.Printf("STATE %s announced=%t instance=%q target=%q err=%q\n",
				svc.Instance, s.Announced, s.Instance, s.HostTarget, text)
		})
		if err != nil {
			return err
		}
	}
	<-stop
	return nil
}

func parse(arg string) (announce.Service, error) {
	name, address, _ := strings.Cut(arg, "=")
	i := strings.LastIndexByte(address, ':')
	if i < 0 {
		return announce.Service{}, fmt.Errorf("%q is not name=host:port", arg)
	}
	port, err := strconv.Atoi(address[i+1:])
	if err != nil {
		return announce.Service{}, err
	}
	t, err := target.Classify(address[:i])
	return announce.Service{Instance: name, Port: port, Target: t}, err
}
