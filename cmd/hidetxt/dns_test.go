package main

import (
	"net"
	"net/netip"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

// a fake DNS server: the name has one A and one AAAA record behind a CNAME
func TestLookupDNS(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var p dnsmessage.Parser
			h, _ := p.Start(buf[:n])
			q, _ := p.Question()
			b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true})
			b.StartQuestions()
			b.Question(q)
			b.StartAnswers()
			rh := dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60}
			b.CNAMEResource(rh, dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName("other.example.")})
			if q.Type == dnsmessage.TypeA {
				b.AResource(rh, dnsmessage.AResource{A: [4]byte{203, 0, 113, 5}})
			} else {
				b.AAAAResource(rh, dnsmessage.AAAAResource{AAAA: netip.MustParseAddr("2001:db8::5").As16()})
			}
			out, _ := b.Finish()
			pc.WriteTo(out, from)
		}
	}()
	got, err := lookupDNS("x.example", []string{pc.LocalAddr().String()})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].String() != "203.0.113.5" || got[1].String() != "2001:db8::5" {
		t.Fatalf("got %v", got)
	}
	if _, err := lookupDNS("x.example", nil); err == nil {
		t.Error("no servers must be an error")
	}
}
