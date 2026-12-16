//go:build linux

package pins

import (
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// ApplyDnsmasq прописывает подмены в dnsmasq роутера (uci dhcp.@dnsmasq[0].address),
// чтобы адрес получали все устройства в сети. Свои прежние записи ztune убирает:
// это записи для доменов из групп pins.
func ApplyDnsmasq(groups []Group, want map[string]string) (changed bool, err error) {
	ours := map[string]bool{}
	for _, g := range groups {
		for _, h := range g.Hosts {
			ours[h] = true
		}
		if g.Domain != "" {
			ours[g.Domain] = true
		}
	}
	out, _ := exec.Command("uci", "-q", "get", "dhcp.@dnsmasq[0].address").Output()
	var keep, have []string
	for _, v := range strings.Fields(string(out)) {
		// формат: /домен/ip
		parts := strings.Split(strings.Trim(v, "'"), "/")
		if len(parts) == 3 && ours[parts[1]] {
			have = append(have, v)
			continue
		}
		keep = append(keep, v)
	}
	var next []string
	for h, ip := range want {
		next = append(next, "/"+h+"/"+ip)
	}
	sort.Strings(have)
	sort.Strings(next)
	if strings.Join(have, " ") == strings.Join(next, " ") {
		return false, nil
	}
	run := func(a ...string) error {
		if o, err := exec.Command("uci", a...).CombinedOutput(); err != nil {
			return fmt.Errorf("uci %s: %v %s", strings.Join(a, " "), err, o)
		}
		return nil
	}
	_ = exec.Command("uci", "-q", "delete", "dhcp.@dnsmasq[0].address").Run()
	for _, v := range append(keep, next...) {
		if err := run("add_list", "dhcp.@dnsmasq[0].address="+v); err != nil {
			return false, err
		}
	}
	if err := run("commit", "dhcp"); err != nil {
		return false, err
	}
	if o, err := exec.Command("/etc/init.d/dnsmasq", "reload").CombinedOutput(); err != nil {
		return false, fmt.Errorf("dnsmasq reload: %v %s", err, o)
	}
	return true, nil
}
