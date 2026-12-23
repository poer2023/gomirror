package ios

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

const (
	mdnsAddr        = "224.0.0.251:5353"
	ServiceTypeFQDN = "_gomirror._tcp.local."
)

// DiscoveredDevice describes a GoMirror iOS companion discovered over LAN mDNS/Bonjour.
type DiscoveredDevice struct {
	Name string
	Host string
	Port int
	TXT  map[string]string
}

// DiscoverLAN queries mDNS for _gomirror._tcp.local. and returns the first discovered device
// (or times out). Users on Tailscale/WireGuard/isolated Wi-Fi can skip discovery with --host.
func DiscoverLAN(ctx context.Context, timeout time.Duration) ([]DiscoveredDevice, error) {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	dCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	raddr, err := net.ResolveUDPAddr("udp4", mdnsAddr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenMulticastUDP("udp4", nil, raddr)
	if err != nil {
		// Fallback to ephemeral unicast UDP socket if multicast bind fails on restricted NICs.
		conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
		if err != nil {
			return nil, err
		}
	}
	defer conn.Close()

	query := buildMDNSPTRQuery(ServiceTypeFQDN)
	_, _ = conn.WriteToUDP(query, raddr)

	results := make(map[string]DiscoveredDevice)
	buf := make([]byte, 4096)

	for {
		select {
		case <-dCtx.Done():
			out := make([]DiscoveredDevice, 0, len(results))
			for _, d := range results {
				out = append(out, d)
			}
			return out, nil
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				// Re-send PTR once halfway through timeout.
				_, _ = conn.WriteToUDP(query, raddr)
				continue
			}
			continue
		}
		if dev, ok := parseMDNSResponse(buf[:n], src); ok {
			key := fmt.Sprintf("%s:%d", dev.Host, dev.Port)
			results[key] = dev
		}
	}
}

func buildMDNSPTRQuery(service string) []byte {
	var b bytes.Buffer
	// DNS Header: ID=0, Flags=0, QDCOUNT=1, ANCOUNT=0, NSCOUNT=0, ARCOUNT=0
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	_ = binary.Write(&b, binary.BigEndian, uint16(1))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	_ = binary.Write(&b, binary.BigEndian, uint16(0))

	writeDNSName(&b, service)
	_ = binary.Write(&b, binary.BigEndian, uint16(12))     // QTYPE = PTR
	_ = binary.Write(&b, binary.BigEndian, uint16(0x8001)) // QU bit + IN class
	return b.Bytes()
}

func writeDNSName(b *bytes.Buffer, name string) {
	trimmed := strings.TrimSuffix(name, ".")
	for _, lbl := range strings.Split(trimmed, ".") {
		if len(lbl) == 0 || len(lbl) > 63 {
			continue
		}
		b.WriteByte(byte(len(lbl)))
		b.WriteString(lbl)
	}
	b.WriteByte(0)
}

func parseMDNSResponse(pkt []byte, src *net.UDPAddr) (DiscoveredDevice, bool) {
	if len(pkt) < 12 {
		return DiscoveredDevice{}, false
	}
	flags := binary.BigEndian.Uint16(pkt[2:4])
	if (flags & 0x8000) == 0 {
		return DiscoveredDevice{}, false // query, not response
	}
	qdCount := int(binary.BigEndian.Uint16(pkt[4:6]))
	anCount := int(binary.BigEndian.Uint16(pkt[6:8]))
	nsCount := int(binary.BigEndian.Uint16(pkt[8:10]))
	arCount := int(binary.BigEndian.Uint16(pkt[10:12]))

	off := 12
	for i := 0; i < qdCount; i++ {
		var ok bool
		_, off, ok = readDNSName(pkt, off)
		if !ok || off+4 > len(pkt) {
			return DiscoveredDevice{}, false
		}
		off += 4
	}

	var matched bool
	var dev DiscoveredDevice
	dev.TXT = make(map[string]string)

	totalRR := anCount + nsCount + arCount
	for i := 0; i < totalRR; i++ {
		name, next, ok := readDNSName(pkt, off)
		if !ok || next+10 > len(pkt) {
			break
		}
		rrType := binary.BigEndian.Uint16(pkt[next : next+2])
		rdLen := int(binary.BigEndian.Uint16(pkt[next+8 : next+10]))
		rdataOff := next + 10
		if rdataOff+rdLen > len(pkt) {
			break
		}
		rdata := pkt[rdataOff : rdataOff+rdLen]

		switch rrType {
		case 12: // PTR
			if strings.EqualFold(name, strings.TrimSuffix(ServiceTypeFQDN, ".")) {
				if target, _, ok2 := readDNSName(pkt, rdataOff); ok2 {
					dev.Name = target
					matched = true
				}
			}
		case 33: // SRV
			if rdLen >= 6 {
				port := int(binary.BigEndian.Uint16(rdata[4:6]))
				if port > 0 {
					dev.Port = port
				}
				if strings.Contains(strings.ToLower(name), "_gomirror._tcp") {
					if dev.Name == "" {
						dev.Name = name
					}
					matched = true
				}
			}
		case 16: // TXT
			for p := 0; p < len(rdata); {
				l := int(rdata[p])
				p++
				if p+l > len(rdata) {
					break
				}
				kv := string(rdata[p : p+l])
				p += l
				if k, v, hasEq := strings.Cut(kv, "="); hasEq {
					dev.TXT[k] = v
				}
			}
		case 1: // A
			if rdLen == 4 && dev.Host == "" {
				dev.Host = net.IP(rdata).String()
			}
		}
		off = rdataOff + rdLen
	}

	if !matched {
		return DiscoveredDevice{}, false
	}
	if dev.Host == "" && src != nil {
		dev.Host = src.IP.String()
	}
	if dev.Port == 0 {
		dev.Port = 5001
	}
	return dev, dev.Host != ""
}

func readDNSName(pkt []byte, off int) (string, int, bool) {
	var labels []string
	cur := off
	endOff := -1
	for jumps := 0; jumps < 16; jumps++ {
		if cur >= len(pkt) {
			return "", 0, false
		}
		l := int(pkt[cur])
		if l == 0 {
			if endOff < 0 {
				endOff = cur + 1
			}
			return strings.Join(labels, "."), endOff, true
		}
		if (l & 0xC0) == 0xC0 {
			if cur+1 >= len(pkt) {
				return "", 0, false
			}
			ptr := int(binary.BigEndian.Uint16(pkt[cur:cur+2]) & 0x3FFF)
			if endOff < 0 {
				endOff = cur + 2
			}
			cur = ptr
			continue
		}
		cur++
		if cur+l > len(pkt) {
			return "", 0, false
		}
		labels = append(labels, string(pkt[cur:cur+l]))
		cur += l
	}
	return "", 0, false
}
