// Package update – автообновление всего, что ztune тянет из интернета:
// zapret2 (nfqws2 + lua), блобы и списки Flowseal, CF-домены tg-ws-proxy, сам ztune.
//
// Правило: новое ставится рядом, проверяется, и только потом подменяет старое.
// Старое остаётся (.old), чтобы откатиться, если после обновления обход сломался.
package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"ztune/internal/config"
	"ztune/internal/engine"
	"ztune/internal/vpnsites"
)

// Client – HTTP к GitHub.
type Client struct {
	HTTP  *http.Client
	Proxy string // префикс-зеркало для скачивания ("" – напрямую)
}

// NewClient создаёт клиента с таймаутами.
func NewClient(c config.Config) *Client {
	return &Client{HTTP: &http.Client{Timeout: 3 * time.Minute}, Proxy: c.GitHubProxy}
}

func (cl *Client) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	if cl.Proxy != "" && !strings.Contains(url, "api.github.com") {
		url = strings.TrimRight(cl.Proxy, "/") + "/" + url
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ztune")
	if strings.Contains(url, "api.github.com/") && strings.Contains(url, "/releases/assets/") {
		// файл релиза через API: редирект уходит на release-assets.githubusercontent.com,
		// а github.com у провайдера бывает заблокирован
		req.Header.Set("Accept", "application/octet-stream")
	}
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// Release – последний релиз репозитория.
type Release struct {
	Tag       string    `json:"tag_name"`
	Body      string    `json:"body"`     // описание релиза (что нового)
	HTML      string    `json:"html_url"` // страница релиза
	Published time.Time `json:"published_at"`
	Assets    []struct {
		Name   string `json:"name"`
		API    string `json:"url"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"` // "sha256:<hex>", GitHub считает сам
	} `json:"assets"`
}

// getAsset качает файл релиза: сначала через API (обходит блокировку github.com),
// потом по обычной ссылке (через зеркало, если оно задано).
func (cl *Client) getAsset(ctx context.Context, r Release, name string, limit int64) ([]byte, error) {
	for _, a := range r.Assets {
		if a.Name != name {
			continue
		}
		var errs []error
		for _, u := range []string{a.API, a.URL} {
			if u == "" {
				continue
			}
			b, err := cl.get(ctx, u, limit)
			if err == nil {
				return b, nil
			}
			errs = append(errs, err)
		}
		return nil, errors.Join(errs...)
	}
	return nil, fmt.Errorf("в релизе %s нет %s", r.Tag, name)
}

// Latest – последний релиз owner/name.
func (cl *Client) Latest(ctx context.Context, repo string) (Release, error) {
	var r Release
	b, err := cl.get(ctx, "https://api.github.com/repos/"+repo+"/releases/latest", 1<<20)
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

func (r Release) asset(name string) string {
	for _, a := range r.Assets {
		if a.Name == name {
			return a.URL
		}
	}
	return ""
}

// ArchDir – папка бинарников zapret2 под текущую архитектуру.
func ArchDir() string {
	switch runtime.GOARCH {
	case "arm64":
		return "linux-arm64"
	case "arm":
		return "linux-arm"
	case "mipsle":
		return "linux-mipsel"
	case "mips":
		return "linux-mips"
	case "amd64":
		return "linux-x86_64"
	}
	return "linux-" + runtime.GOARCH
}

// Zapret2Result – итог обновления zapret2.
type Zapret2Result struct {
	From, To string
	Updated  bool
	// Rollback возвращает прежний zapret2 (если обновление поставлено).
	Rollback func() error
}

// Zapret2 ставит новый релиз zapret2, если он вышел. Перезапуск движка – на вызывающем.
func (cl *Client) Zapret2(ctx context.Context, c config.Config, current string) (Zapret2Result, error) {
	res := Zapret2Result{From: current}
	rel, err := cl.Latest(ctx, c.Zapret2Repo)
	if err != nil {
		return res, err
	}
	res.To = rel.Tag
	if rel.Tag == current {
		return res, nil
	}
	name := fmt.Sprintf("zapret2-%s-openwrt-embedded.tar.gz", rel.Tag)
	if rel.asset(name) == "" {
		return res, fmt.Errorf("в релизе %s нет %s", rel.Tag, name)
	}
	tgz, err := cl.getAsset(ctx, rel, name, 64<<20)
	if err != nil {
		return res, err
	}
	if err := cl.verify(ctx, rel, name, tgz); err != nil {
		return res, err
	}
	staging := c.ZapretDir + ".new"
	_ = os.RemoveAll(staging)
	if err := extractZapret(tgz, staging); err != nil {
		_ = os.RemoveAll(staging)
		return res, err
	}
	// новый бинарник должен хотя бы запускаться на этой железке
	if out, err := exec.Command(filepath.Join(staging, "nfqws2"), "--version").CombinedOutput(); err != nil {
		_ = os.RemoveAll(staging)
		return res, fmt.Errorf("новый nfqws2 не запускается: %v %s", err, out)
	}
	old := c.ZapretDir + ".old"
	_ = os.RemoveAll(old)
	if _, err := os.Stat(c.ZapretDir); err == nil {
		if err := os.Rename(c.ZapretDir, old); err != nil {
			return res, err
		}
	}
	if err := os.Rename(staging, c.ZapretDir); err != nil {
		_ = os.Rename(old, c.ZapretDir)
		return res, err
	}
	res.Updated = true
	res.Rollback = func() error {
		if _, err := os.Stat(old); err != nil {
			return fmt.Errorf("нет %s для отката", old)
		}
		_ = os.RemoveAll(c.ZapretDir + ".bad")
		if err := os.Rename(c.ZapretDir, c.ZapretDir+".bad"); err != nil {
			return err
		}
		return os.Rename(old, c.ZapretDir)
	}
	return res, nil
}

// verify сверяет sha256 файла релиза: по digest из API GitHub, а если его нет –
// по sha256sum.txt релиза. Без того и другого файл не ставим.
func (cl *Client) verify(ctx context.Context, r Release, name string, data []byte) error {
	for _, a := range r.Assets {
		if a.Name == name && strings.HasPrefix(a.Digest, "sha256:") {
			h := sha256.Sum256(data)
			if strings.EqualFold(strings.TrimPrefix(a.Digest, "sha256:"), hex.EncodeToString(h[:])) {
				return nil
			}
			return fmt.Errorf("%s: sha256 не совпал с digest релиза", name)
		}
	}
	if r.asset("sha256sum.txt") == "" {
		return fmt.Errorf("%s: нечем проверить sha256 (нет digest и sha256sum.txt)", name)
	}
	sums, err := cl.getAsset(ctx, r, "sha256sum.txt", 1<<20)
	if err != nil {
		return err
	}
	return checkSHA(data, name, string(sums))
}

func checkSHA(data []byte, name, sums string) error {
	h := sha256.Sum256(data)
	got := hex.EncodeToString(h[:])
	for _, line := range strings.Split(sums, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			if strings.EqualFold(f[0], got) {
				return nil
			}
			return fmt.Errorf("%s: sha256 не совпал", name)
		}
	}
	return fmt.Errorf("%s нет в sha256sum.txt", name)
}

// extractZapret вынимает из архива nfqws2 под нашу архитектуру и lua/*.
func extractZapret(tgz []byte, dst string) error {
	gz, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	arch := ArchDir()
	gotBin := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		// zapret2-vX/binaries/linux-arm64/nfqws2, zapret2-vX/lua/*.lua.gz
		parts := strings.Split(h.Name, "/")
		if len(parts) < 3 {
			continue
		}
		rel := strings.Join(parts[1:], "/")
		var out string
		mode := os.FileMode(0o644)
		switch {
		case rel == "binaries/"+arch+"/nfqws2":
			out, mode, gotBin = filepath.Join(dst, "nfqws2"), 0o755, true
		case strings.HasPrefix(rel, "lua/") && !strings.Contains(rel[4:], "/"):
			out = filepath.Join(dst, "lua", path.Base(rel))
		default:
			continue
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, io.LimitReader(tr, 32<<20)); err != nil {
			f.Close()
			return err
		}
		f.Close()
	}
	if !gotBin {
		return fmt.Errorf("в архиве нет binaries/%s/nfqws2", arch)
	}
	return nil
}

// Blobs скачивает блобы Flowseal. Возвращает число изменённых файлов.
func (cl *Client) Blobs(ctx context.Context, c config.Config) (int, error) {
	base := "https://raw.githubusercontent.com/" + c.FlowsealRepo + "/main/bin/"
	changed := 0
	var errs []string
	names := make([]string, 0, len(engine.FlowsealBlobs))
	for _, f := range engine.FlowsealBlobs {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		b, err := cl.get(ctx, base+f, 64<<10)
		if err != nil || len(b) == 0 {
			errs = append(errs, f)
			continue
		}
		p := filepath.Join(c.BlobDir, f)
		if old, _ := os.ReadFile(p); bytes.Equal(old, b) {
			continue
		}
		if err := config.WriteFileAtomic(p, b, 0o644); err != nil {
			return changed, err
		}
		changed++
	}
	if len(errs) > 0 {
		return changed, fmt.Errorf("не скачались: %s", strings.Join(errs, ", "))
	}
	return changed, nil
}

// Lists собирает хостлисты: встроенные + свежие из Flowseal. Пользовательские *-user.txt не трогает.
func (cl *Client) Lists(ctx context.Context, c config.Config) (int, error) {
	base := "https://raw.githubusercontent.com/" + c.FlowsealRepo + "/main/lists/"
	remote := func(name string) []string {
		b, err := cl.get(ctx, base+name, 4<<20)
		if err != nil {
			return nil
		}
		return strings.Split(string(b), "\n")
	}
	user := func(name string) []string {
		b, _ := os.ReadFile(filepath.Join(c.ListDir, name))
		return append(strings.Split(string(b), "\n"), vpnsites.BypassFor(c.StateDir, strings.TrimSuffix(name, "-user.txt"))...)
	}
	general := remote("list-general.txt")
	var discordRemote []string
	for _, d := range general {
		if strings.Contains(d, "discord") || strings.Contains(d, "dis.gd") {
			discordRemote = append(discordRemote, d)
		}
	}
	files := map[string][]string{
		"youtube.txt":   merge(YouTubeDomains, remote("list-google.txt"), user("youtube-user.txt")),
		"discord.txt":   merge(DiscordDomains, discordRemote, user("discord-user.txt")),
		"pinterest.txt": merge(PinterestDomains, user("pinterest-user.txt")),
		// домены Cloudflare для Telegram-WS: без обхода DPI режет их по SNI
		config.TelegramList: merge(TelegramDomains, cl.CFDomains(ctx)),
		// свои сайты, идут со стратегией Discord. web.telegram.org здесь для тех, кто выключил tg_relay,
		// и чтобы список не был пустым: пустой nfqws2 понял бы как «любой сайт»
		"general.txt": merge(TelegramDomains, user("general-user.txt")),
	}
	userFiles := []string{"youtube-user.txt", "discord-user.txt", "pinterest-user.txt", "general-user.txt"}
	for cat, doms := range ExtraLists {
		files[cat+".txt"] = merge(doms, user(cat+"-user.txt"))
		userFiles = append(userFiles, cat+"-user.txt")
	}
	changed := 0
	for name, lines := range files {
		data := []byte(strings.Join(lines, "\n") + "\n")
		p := filepath.Join(c.ListDir, name)
		if old, _ := os.ReadFile(p); bytes.Equal(old, data) {
			continue
		}
		if err := config.WriteFileAtomic(p, data, 0o644); err != nil {
			return changed, err
		}
		changed++
	}
	// пустые пользовательские файлы-заготовки
	for _, u := range userFiles {
		p := filepath.Join(c.ListDir, u)
		if _, err := os.Stat(p); os.IsNotExist(err) {
			_ = config.WriteFileAtomic(p, []byte("# свои домены, по одному на строку\n"), 0o644)
		}
	}
	return changed, nil
}

// EnsureTelegramList создаёт список доменов Telegram, если его ещё нет (обновились с версии, где он был в general.txt).
func (cl *Client) EnsureTelegramList(ctx context.Context, c config.Config) error {
	p := filepath.Join(c.ListDir, config.TelegramList)
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	return config.WriteFileAtomic(p, []byte(strings.Join(merge(TelegramDomains, cl.CFDomains(ctx)), "\n")+"\n"), 0o644)
}

func merge(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lists {
		for _, d := range l {
			d = strings.TrimSpace(strings.ToLower(d))
			if d == "" || strings.HasPrefix(d, "#") || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

// Self обновляет сам ztune из релизов SelfRepo (ассет ztune-linux-<arch>).
// После успешной замены процесс надо перезапустить (procd сделает это сам при выходе).
func (cl *Client) Self(ctx context.Context, c config.Config, version, exe string) (string, bool, error) {
	rel, newer, err := cl.CheckSelf(ctx, c, version)
	if err != nil || !newer {
		return version, false, err
	}
	name := "ztune-linux-" + strings.TrimPrefix(ArchDir(), "linux-")
	url := rel.asset(name)
	if url == "" {
		return version, false, fmt.Errorf("в релизе %s нет %s", rel.Tag, name)
	}
	bin, err := cl.getAsset(ctx, rel, name, 64<<20)
	if err != nil {
		return version, false, err
	}
	if err := cl.verify(ctx, rel, name, bin); err != nil {
		return version, false, err
	}
	tmp := exe + ".new"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return version, false, err
	}
	if out, err := exec.Command(tmp, "version").CombinedOutput(); err != nil {
		_ = os.Remove(tmp)
		return version, false, fmt.Errorf("новый ztune не запускается: %v %s", err, out)
	}
	_ = os.Rename(exe, exe+".old")
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Rename(exe+".old", exe)
		return version, false, err
	}
	return rel.Tag, true, nil
}

// CheckSelf смотрит последний релиз SelfRepo и говорит, новее ли он запущенной версии.
func (cl *Client) CheckSelf(ctx context.Context, c config.Config, version string) (Release, bool, error) {
	if c.SelfRepo == "" || c.SelfRepo == "off" {
		return Release{}, false, nil
	}
	rel, err := cl.Latest(ctx, c.SelfRepo)
	if err != nil {
		return rel, false, err
	}
	return rel, Newer(rel.Tag, rel.Published, version), nil
}

// Newer: релиз tag новее запущенной версии? Релизы – vX.Y.Z. Своя сборка (build.ps1)
// помечена временем сборки "2006.01.02-1504": тогда новее релиз, опубликованный позже неё.
// "dev" и непонятные версии обновлений не предлагают.
func Newer(tag string, published time.Time, version string) bool {
	if tag == "" || tag == version {
		return false
	}
	rt, ok := semver(tag)
	if !ok {
		return false
	}
	// метка сборки "2026.12.16-2046" (UTC, build.ps1) сама похожа на semver, поэтому проверяется первой
	if built, err := time.Parse("2006.01.02-1504", version); err == nil {
		return published.After(built)
	}
	if lv, ok := semver(version); ok {
		for i := range rt {
			if rt[i] != lv[i] {
				return rt[i] > lv[i]
			}
		}
	}
	return false
}

func semver(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
