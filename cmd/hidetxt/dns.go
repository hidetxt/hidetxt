package main

import (
	"bufio"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// dnsCmd prints the A and AAAA records of a name, one address per line, asked straight from the DNS servers the
// system uses. The installer checks a domain with it: getent reads /etc/hosts and drops AAAA records on a server
// without IPv6, which is exactly where a stray AAAA record breaks the certificate. Exit 2: no answer from DNS at all.
func dnsCmd(args []string) {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: hidetxt dns NAME")
		os.Exit(1)
	}
	addrs, err := lookupDNS(args[0], nameservers())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	for _, a := range addrs {
		fmt.Println(a)
	}
}

// nameservers are the upstream servers: systemd-resolved's stub answers from /etc/hosts too, so its own list wins.
func nameservers() []string {
	for _, f := range []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"} {
		var out []string
		file, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(file)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) >= 2 && fields[0] == "nameserver" {
				if a, err := netip.ParseAddr(fields[1]); err == nil && !a.IsLoopback() {
					out = append(out, netip.AddrPortFrom(a.WithZone(""), 53).String())
				}
			}
		}
		file.Close()
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func lookupDNS(name string, servers []string) ([]netip.Addr, error) {
	if len(servers) == 0 {
		return nil, errors.New("no DNS server found in resolv.conf")
	}
	var addrs []netip.Addr
	for _, t := range []dnsmessage.Type{dnsmessage.TypeA, dnsmessage.TypeAAAA} {
		var lastErr error
		answered := false
		for _, s := range servers {
			got, err := queryDNS(name, t, s)
			if err != nil {
				lastErr = err
				continue
			}
			addrs, answered = append(addrs, got...), true
			break
		}
		if !answered {
			return nil, lastErr
		}
	}
	return addrs, nil
}

// queryDNS asks one server for one record type over UDP; a truncated answer is asked again over TCP.
func queryDNS(name string, t dnsmessage.Type, server string) ([]netip.Addr, error) {
	n, err := dnsmessage.NewName(strings.TrimSuffix(name, ".") + ".")
	if err != nil {
		return nil, err
	}
	var idb [2]byte
	rand.Read(idb[:])
	id := binary.BigEndian.Uint16(idb[:])
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: true})
	b.StartQuestions()
	b.Question(dnsmessage.Question{Name: n, Type: t, Class: dnsmessage.ClassINET})
	q, err := b.Finish()
	if err != nil {
		return nil, err
	}
	resp, err := exchange("udp", server, q)
	if err != nil {
		return nil, err
	}
	var p dnsmessage.Parser
	h, err := p.Start(resp)
	if err != nil || h.ID != id {
		return nil, fmt.Errorf("bad DNS answer from %s", server)
	}
	if h.Truncated {
		if resp, err = exchange("tcp", server, q); err != nil {
			return nil, err
		}
		if h, err = p.Start(resp); err != nil || h.ID != id {
			return nil, fmt.Errorf("bad DNS answer from %s", server)
		}
	}
	switch h.RCode {
	case dnsmessage.RCodeSuccess, dnsmessage.RCodeNameError:
	default:
		return nil, fmt.Errorf("DNS server %s answered %v", server, h.RCode)
	}
	if err := p.SkipAllQuestions(); err != nil {
		return nil, err
	}
	var out []netip.Addr
	for {
		rh, err := p.AnswerHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch {
		case rh.Type == dnsmessage.TypeA && t == dnsmessage.TypeA:
			r, err := p.AResource()
			if err != nil {
				return nil, err
			}
			out = append(out, netip.AddrFrom4(r.A))
		case rh.Type == dnsmessage.TypeAAAA && t == dnsmessage.TypeAAAA:
			r, err := p.AAAAResource()
			if err != nil {
				return nil, err
			}
			out = append(out, netip.AddrFrom16(r.AAAA))
		default:
			// CNAME and the like: the resolver already followed them and put the final records next to them
			if err := p.SkipAnswer(); err != nil {
				return nil, err
			}
		}
	}
}

func exchange(network, server string, q []byte) ([]byte, error) {
	c, err := net.DialTimeout(network, server, 3*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if network == "tcp" {
		q = append([]byte{byte(len(q) >> 8), byte(len(q))}, q...)
	}
	if _, err := c.Write(q); err != nil {
		return nil, err
	}
	if network == "udp" {
		buf := make([]byte, 1232)
		n, err := c.Read(buf)
		return buf[:n], err
	}
	var l [2]byte
	if _, err := io.ReadFull(c, l[:]); err != nil {
		return nil, err
	}
	buf := make([]byte, binary.BigEndian.Uint16(l[:]))
	_, err = io.ReadFull(c, buf)
	return buf, err
}
