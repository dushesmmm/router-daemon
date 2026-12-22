package engine

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ztune/internal/config"
	"ztune/internal/strategy"
)

// Файлы боевого движка на роутере.
const (
	ProdArgsFile = "engine.args" // в StateDir: по аргументу на строку
	EngineInit   = "/etc/init.d/ztune-engine"
)

// NfqwsBin – путь к nfqws2.
func NfqwsBin(c config.Config) string { return filepath.Join(c.ZapretDir, "nfqws2") }

// DetectWAN ищет интерфейс маршрута по умолчанию в /proc/net/route.
func DetectWAN(c config.Config) (string, error) {
	if c.WANIface != "" {
		return c.WANIface, nil
	}
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return "", err
	}
	defer f.Close()
	best, bestMetric := "", int64(1<<62)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) < 8 || fs[1] != "00000000" || fs[7] != "00000000" {
			continue
		}
		m, _ := strconv.ParseInt(fs[6], 10, 64)
		if strings.HasPrefix(fs[0], "tun") || strings.HasPrefix(fs[0], "wg") {
			continue // VPN-интерфейсы – не WAN
		}
		if m < bestMetric {
			best, bestMetric = fs[0], m
		}
	}
	if best == "" {
		return "", fmt.Errorf("не нашёл маршрут по умолчанию; задай wan_iface в конфиге")
	}
	return best, nil
}

// NftApply применяет набор правил через nft -f -.
func NftApply(rules string) error {
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nft: %v: %s", err, tail(string(out), 600))
	}
	return nil
}

// FwUp ставит таблицу ztune.
func FwUp(c config.Config) error {
	wan, err := DetectWAN(c)
	if err != nil {
		return err
	}
	port := 0
	if c.TGRelay {
		if _, p, ok := strings.Cut(c.TGRelayListen, ":"); ok {
			port, _ = strconv.Atoi(p)
		}
	}
	err = NftApply(Ruleset(c, wan, port))
	if err != nil && c.NoTCPTimestamps {
		// старый nft или ядро не умеют убирать опции TCP: обход важнее, ставим правила без этого
		c.NoTCPTimestamps = false
		if NftApply(Ruleset(c, wan, port)) == nil {
			fmt.Fprintf(os.Stderr, "timestamps у клиентов не убираю: %v\n", err)
			return nil
		}
	}
	return err
}

// FwDown снимает таблицу ztune.
func FwDown() error { return NftApply(RulesetDown()) }

// linuxTester – тестовый nfqws2 на очереди QueueTest.
type linuxTester struct{ *proc }

// StartTestLinux запускает тестовый nfqws2 с кандидатом.
func StartTestLinux(c config.Config, s strategy.Strategy) (Tester, error) {
	args := []string{fmt.Sprintf("--qnum=%d", c.QueueTest), fmt.Sprintf("--fwmark=0x%x", c.DescMark)}
	args = append(args, TestArgs(c, filepath.Join(c.ZapretDir, "lua"), s)...)
	p, err := startProc(c.ZapretDir, NfqwsBin(c), args)
	if err != nil {
		return nil, err
	}
	return linuxTester{p}, nil
}

// WriteProd записывает боевые аргументы (по одному на строку). Возвращает прежнее содержимое для отката.
func WriteProd(c config.Config, args []string) (prev []byte, err error) {
	path := filepath.Join(c.StateDir, ProdArgsFile)
	prev, _ = os.ReadFile(path)
	return prev, config.WriteFileAtomic(path, []byte(strings.Join(args, "\n")+"\n"), 0o644)
}

// RestoreProd возвращает прежние боевые аргументы.
func RestoreProd(c config.Config, prev []byte) error {
	return config.WriteFileAtomic(filepath.Join(c.StateDir, ProdArgsFile), prev, 0o644)
}

// RestartProd перезапускает боевой nfqws2 через procd и проверяет, что он жив.
func RestartProd() error {
	out, err := exec.Command(EngineInit, "restart").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s restart: %v: %s", EngineInit, err, tail(string(out), 400))
	}
	time.Sleep(1200 * time.Millisecond)
	if !ProdRunning() {
		return fmt.Errorf("боевой nfqws2 не запустился (logread | grep nfqws2)")
	}
	return nil
}

// ProdRunning – есть ли процесс nfqws2 на боевой очереди.
func ProdRunning() bool {
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err != nil {
			continue
		}
		cl := string(b)
		if strings.Contains(cl, "nfqws2") && strings.Contains(cl, "--name=youtube") {
			return true
		}
	}
	return false
}

// DryRun проверяет аргументы через nfqws2 --dry-run.
func DryRun(c config.Config, args []string) error {
	out, err := exec.Command(NfqwsBin(c), append([]string{"--dry-run"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("nfqws2 --dry-run: %v: %s", err, tail(string(out), 600))
	}
	return nil
}
