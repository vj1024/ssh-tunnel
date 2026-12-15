// Package netmon reports local network changes by polling interface
// addresses. Shells on platforms without a notification API use it to tell the
// engine that connectivity changed.
package netmon

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

// DefaultInterval is how often interfaces are polled.
const DefaultInterval = 3 * time.Second

// Run polls until ctx is done and calls onChanged (on its own goroutine,
// debounced to at most once per interval) whenever the set of addresses changed.
func Run(ctx context.Context, interval time.Duration, onChanged func()) {
	if interval <= 0 {
		interval = DefaultInterval
	}
	go func() {
		last := snapshot()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				next := snapshot()
				if next != last {
					last = next
					onChanged()
				}
			}
		}
	}()
}

// snapshot lists the routable addresses of all interfaces that are up. IPv6
// link-local addresses are skipped: they churn without changing connectivity.
func snapshot() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok && !ipnet.IP.IsLinkLocalUnicast() {
				fmt.Fprintf(&b, "%s %s\n", ifi.Name, ipnet)
			}
		}
	}
	return b.String()
}
