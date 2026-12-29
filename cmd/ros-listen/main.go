// Command ros-listen prints what RouterOS "listen" reports for one or more
// menus, with a timestamp per sentence. It is a tool for finding out which
// menus push changes, and how often, before a path relies on them.
//
//	ros-listen -addr router.example.com:8729 -ca ca.crt -user <user> interface system/identity
//	ros-listen -addr router.example.com:8729 -ca ca.crt -user <user> -raw "/interface/monitor-traffic =interface=ether1"
//
// The password is read from ROS_PASSWORD.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi"
)

func main() {
	addr := flag.String("addr", "", "device host:port (api-ssl, usually :8729)")
	user := flag.String("user", "", "RouterOS user")
	ca := flag.String("ca", "", "PEM file with the CA of the device certificate (default: system pool)")
	plain := flag.Bool("plain", false, "use the unencrypted api service (tcp/8728); for labs only")
	raw := flag.Bool("raw", false, "each argument is a whole command, words separated by spaces, e.g. \"/interface/monitor-traffic =interface=ether1\"")
	flag.Parse()
	if *addr == "" || *user == "" || flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: ros-listen -addr host:port -user name [-ca ca.crt] menu...")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	if !*plain {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if host, _, err := net.SplitHostPort(*addr); err == nil {
			cfg.ServerName = host
		}
		if *ca != "" {
			pem, err := os.ReadFile(*ca)
			if err != nil {
				log.Fatal(err)
			}
			cfg.RootCAs = x509.NewCertPool()
			if !cfg.RootCAs.AppendCertsFromPEM(pem) {
				log.Fatalf("no certificates in %s", *ca)
			}
		}
		conn = tls.Client(conn, cfg)
	}
	api, err := rosapi.New(ctx, conn, *user, os.Getenv("ROS_PASSWORD"))
	if err != nil {
		log.Fatal(err)
	}
	defer api.Close()

	var wg sync.WaitGroup
	for _, menu := range flag.Args() {
		wg.Add(1)
		go func(menu string) {
			defer wg.Done()
			stream := func(fn func(rosapi.Reply)) error { return api.Listen(ctx, menu, fn) }
			if *raw {
				stream = func(fn func(rosapi.Reply)) error { return api.Stream(ctx, fn, strings.Fields(menu)...) }
			}
			err := stream(func(r rosapi.Reply) {
				keys := make([]string, 0, len(r.Attrs))
				for k := range r.Attrs {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				var b strings.Builder
				for _, k := range keys {
					fmt.Fprintf(&b, " %s=%s", k, r.Attrs[k])
				}
				fmt.Printf("%s %s%s\n", time.Now().Format("15:04:05.000"), menu, b.String())
			})
			if err != nil {
				fmt.Printf("%s %s ERROR %v\n", time.Now().Format("15:04:05.000"), menu, err)
			}
		}(menu)
	}
	fmt.Printf("%s listening on %s\n", time.Now().Format("15:04:05.000"), strings.Join(flag.Args(), ", "))
	wg.Wait()
}
