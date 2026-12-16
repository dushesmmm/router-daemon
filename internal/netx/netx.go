// Package netx – сетевые соединения тестера и ретранслятора.
//
// На роутере тестовый трафик помечается fwmark (SO_MARK), чтобы его забирала
// тестовая очередь nfqws2, а боевая – нет. На Windows метки нет: тестовый трафик
// выделяется диапазоном исходных портов, а сокет привязывается к физическому
// интерфейсу, чтобы не уйти в TUN от VPN-клиента.
package netx

import (
	"context"
	"fmt"
	"math/rand"
	"net"
	"strings"
	"sync"
	"time"
)

// Options – как открывать соединения.
type Options struct {
	Mark      uint32 // SO_MARK (только Linux); 0 – без метки
	BindIP    string // локальный IP (Windows/dev); "" – любой
	PortLo    int    // диапазон исходных портов (вместе с BindIP); 0 – любой
	PortHi    int
	DNSServer string // "ip:53"; "" – системный резолвер
	Timeout   time.Duration
}

// Dialer открывает TCP/UDP-соединения по Options.
type Dialer struct {
	o        Options
	resolver *net.Resolver
	doh      *doh
	via      map[string]*doh // DoH-серверы для LookupVia
	mu       sync.Mutex
	rnd      *rand.Rand
}

// New создаёт Dialer.
func New(o Options) *Dialer {
	if o.Timeout == 0 {
		o.Timeout = 8 * time.Second
	}
	d := &Dialer{o: o, rnd: rand.New(rand.NewSource(time.Now().UnixNano()))}
	if strings.HasPrefix(o.DNSServer, "https://") {
		d.doh = newDoH(o.DNSServer, d)
	} else if o.DNSServer != "" {
		d.resolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				// DNS-запросы тоже идут мимо TUN и с меткой
				nd := &net.Dialer{Timeout: d.o.Timeout, Control: controlFunc(d.o.Mark)}
				ip := net.ParseIP(d.o.BindIP)
				if strings.HasPrefix(network, "udp") {
					network = "udp4"
					if ip != nil {
						nd.LocalAddr = &net.UDPAddr{IP: ip}
					}
				} else {
					network = "tcp4"
					if ip != nil {
						nd.LocalAddr = &net.TCPAddr{IP: ip}
					}
				}
				return nd.DialContext(ctx, network, o.DNSServer)
			},
		}
	} else {
		d.resolver = net.DefaultResolver
	}
	return d
}

// Opts возвращает настройки.
func (d *Dialer) Opts() Options { return d.o }

func (d *Dialer) base(port int) *net.Dialer {
	nd := &net.Dialer{Timeout: d.o.Timeout, Control: controlFunc(d.o.Mark)}
	if d.o.BindIP != "" {
		ip := net.ParseIP(d.o.BindIP)
		nd.LocalAddr = &net.TCPAddr{IP: ip, Port: port}
	}
	return nd
}

func (d *Dialer) randPort() int {
	if d.o.PortLo <= 0 || d.o.PortHi < d.o.PortLo {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.o.PortLo + d.rnd.Intn(d.o.PortHi-d.o.PortLo+1)
}

// LookupIPv4 резолвит имя в IPv4-адреса.
func (d *Dialer) LookupIPv4(ctx context.Context, host string) ([]string, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []string{host}, nil
	}
	if ip := PinFor(host); ip != "" {
		return []string{ip}, nil
	}
	if d.doh != nil {
		return d.doh.lookup(ctx, host)
	}
	addrs, err := d.resolver.LookupIP(ctx, "ip4", host)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.String())
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: нет IPv4", host)
	}
	return out, nil
}

// DialTCP соединяется с addr ("host:port" или "ip:port"). IPv4 only.
func (d *Dialer) DialTCP(ctx context.Context, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := d.LookupIPv4(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("dns: %w", err)
	}
	var last error
	for _, ip := range ips[:min(len(ips), 3)] {
		for attempt := 0; attempt < 3; attempt++ {
			c, err := d.base(d.randPort()).DialContext(ctx, "tcp4", net.JoinHostPort(ip, port))
			if err == nil {
				return c, nil
			}
			last = err
			// занятый порт из диапазона – пробуем другой; прочие ошибки – следующий IP
			if !isAddrInUse(err) {
				break
			}
		}
	}
	return nil, last
}

// DialUDP открывает «подключённый» UDP-сокет к addr.
func (d *Dialer) DialUDP(ctx context.Context, addr string) (net.Conn, error) {
	nd := &net.Dialer{Timeout: d.o.Timeout, Control: controlFunc(d.o.Mark)}
	if d.o.BindIP != "" {
		nd.LocalAddr = &net.UDPAddr{IP: net.ParseIP(d.o.BindIP), Port: d.randPort()}
	}
	return nd.DialContext(ctx, "udp4", addr)
}

func isAddrInUse(err error) bool {
	s := err.Error()
	return strings.Contains(s, "address already in use") || strings.Contains(s, "Only one usage of each socket address")
}

// FirstIPv4 – первый IPv4 интерфейса по имени (для Windows-режима: "Беспроводная сеть").
func FirstIPv4(iface string) (string, error) {
	ifi, err := net.InterfaceByName(iface)
	if err != nil {
		return "", err
	}
	addrs, err := ifi.Addrs()
	if err != nil {
		return "", err
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
			return ipn.IP.String(), nil
		}
	}
	return "", fmt.Errorf("у %s нет IPv4", iface)
}

var pins sync.Map // домен → IP

// SetPins задаёт подмены адресов для всех Dialer (домены, чей адрес режется по IP).
func SetPins(m map[string]string) {
	pins.Range(func(k, _ any) bool { pins.Delete(k); return true })
	for h, ip := range m {
		pins.Store(strings.ToLower(h), ip)
	}
}

// PinFor – подменённый адрес для host или его родительского домена ("" если нет).
func PinFor(host string) string {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	for {
		if v, ok := pins.Load(h); ok {
			return v.(string)
		}
		i := strings.IndexByte(h, '.')
		if i < 0 {
			return ""
		}
		h = h[i+1:]
	}
}

// Pins – текущие подмены (копия).
func Pins() map[string]string {
	m := map[string]string{}
	pins.Range(func(k, v any) bool { m[k.(string)] = v.(string); return true })
	return m
}
