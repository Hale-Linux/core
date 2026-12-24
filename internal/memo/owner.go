package memo

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
)

// ErrStranger means that a program of somebody else answers at the address. That
// can be when the assistant fell over and another person took its port.
var ErrStranger = errors.New("another person's program is at the assistant's address")

// dial connects to the assistant, and only to one that this person runs: what a
// person asks is not for others on the computer.
func dial(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if err := ours(conn.RemoteAddr()); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func ours(remote net.Addr) error {
	at, err := netip.ParseAddrPort(remote.String())
	if err != nil {
		return err
	}
	file := "/proc/net/tcp"
	if !at.Addr().Unmap().Is4() {
		file = "/proc/net/tcp6"
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	owners, err := listeners(f, at)
	switch {
	case err != nil:
		return err
	case len(owners) == 0:
		return errors.New("nobody listens at the assistant's address")
	case slices.ContainsFunc(owners, func(uid int) bool { return uid != os.Getuid() }):
		return ErrStranger
	}
	return nil
}

// listeners finds in a table of the kernel who listens at an address.
func listeners(table io.Reader, at netip.AddrPort) (owners []int, err error) {
	const listening = "0A"
	s := bufio.NewScanner(table)
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) < 8 || f[3] != listening {
			continue
		}
		where, port, _ := strings.Cut(f[1], ":")
		if n, err := strconv.ParseUint(port, 16, 16); err != nil || uint16(n) != at.Port() {
			continue
		}
		addr, err := address(where)
		if err != nil {
			return nil, err
		}
		if addr != at.Addr().Unmap() && !addr.IsUnspecified() {
			continue
		}
		uid, err := strconv.Atoi(f[7])
		if err != nil {
			return nil, err
		}
		owners = append(owners, uid)
	}
	return owners, s.Err()
}

// address reads the kernel's way to write one: words of four bytes, each turned
// around on the computers we run on.
func address(s string) (netip.Addr, error) {
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw)%4 != 0 {
		return netip.Addr{}, fmt.Errorf("%q is not an address", s)
	}
	for i := 0; i < len(raw); i += 4 {
		slices.Reverse(raw[i : i+4])
	}
	addr, ok := netip.AddrFromSlice(raw)
	if !ok {
		return netip.Addr{}, fmt.Errorf("%q is not an address", s)
	}
	return addr.Unmap(), nil
}
