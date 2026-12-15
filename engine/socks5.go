package engine

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"time"
)

// A minimal SOCKS5 server side (RFC 1928): no authentication, CONNECT only.
// Hostnames are passed to the SSH server unresolved, so intranet names are
// resolved on the server side where they exist.

const (
	socksVersion       = 5
	socksNoAuth        = 0
	socksNoAcceptAuth  = 0xff
	socksCmdConnect    = 1
	socksAtypIPv4      = 1
	socksAtypName      = 3
	socksAtypIPv6      = 4
	socksReplySuccess  = 0
	socksReplyFailure  = 1
	socksReplyNoCmd    = 7
	socksReplyNoAtyp   = 8
	socksReadThreshold = 4096 // longest name we are willing to read
)

var errSocksAbort = errors.New("socks5: handshake aborted")

// socks5Handshake performs the greeting and CONNECT exchange and returns the
// destination as "host:port". On failure it has already sent the error reply.
func socks5Handshake(c net.Conn, timeout time.Duration) (string, error) {
	c.SetDeadline(time.Now().Add(timeout))
	defer c.SetDeadline(time.Time{})

	// Greeting: version, method count, methods. Only "no authentication" is offered.
	var head [2]byte
	if _, err := io.ReadFull(c, head[:]); err != nil || head[0] != socksVersion || head[1] == 0 {
		return "", errSocksAbort
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return "", errSocksAbort
	}
	acceptsNoAuth := false
	for _, m := range methods {
		if m == socksNoAuth {
			acceptsNoAuth = true
		}
	}
	if !acceptsNoAuth {
		c.Write([]byte{socksVersion, socksNoAcceptAuth})
		return "", errSocksAbort
	}
	if _, err := c.Write([]byte{socksVersion, socksNoAuth}); err != nil {
		return "", errSocksAbort
	}

	// Request: version, command, reserved, address type, address, port.
	var req [4]byte
	if _, err := io.ReadFull(c, req[:]); err != nil || req[0] != socksVersion {
		return "", errSocksAbort
	}
	if req[1] != socksCmdConnect {
		socks5Reply(c, socksReplyNoCmd)
		return "", errSocksAbort
	}
	var host string
	switch req[3] {
	case socksAtypIPv4:
		var ip [4]byte
		if _, err := io.ReadFull(c, ip[:]); err != nil {
			return "", errSocksAbort
		}
		host = net.IP(ip[:]).String()
	case socksAtypIPv6:
		var ip [16]byte
		if _, err := io.ReadFull(c, ip[:]); err != nil {
			return "", errSocksAbort
		}
		host = net.IP(ip[:]).String()
	case socksAtypName:
		var size [1]byte
		if _, err := io.ReadFull(c, size[:]); err != nil || size[0] == 0 {
			return "", errSocksAbort
		}
		name := make([]byte, int(size[0]))
		if _, err := io.ReadFull(c, name); err != nil {
			return "", errSocksAbort
		}
		host = string(name)
	default:
		socks5Reply(c, socksReplyNoAtyp)
		return "", errSocksAbort
	}
	var p [2]byte
	if _, err := io.ReadFull(c, p[:]); err != nil {
		return "", errSocksAbort
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(p[:])))), nil
}

// socks5Reply sends a reply carrying a zero bound address.
func socks5Reply(c net.Conn, code byte) {
	c.Write([]byte{socksVersion, code, 0, socksAtypIPv4, 0, 0, 0, 0, 0, 0})
}
