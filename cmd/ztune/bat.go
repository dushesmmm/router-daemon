package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ztune/internal/config"
	"ztune/internal/engine"
	"ztune/internal/strategy"
	"ztune/internal/tune"
	"ztune/internal/winbat"
)

// cmdBat собирает батник для Flowseal из лучших стратегий YouTube и Discord в рейтинге.
// По умолчанию пишет "general (ZTUNE).bat" в папку Flowseal (родитель blob_dir, то есть bin\).
func cmdBat(c config.Config, args []string) error {
	out := filepath.Join(filepath.Dir(c.BlobDir), "general (ZTUNE).bat")
	for i := 0; i < len(args); i++ {
		if (args[i] == "--out" || args[i] == "-o") && i+1 < len(args) {
			out = args[i+1]
			i++
		}
	}
	st, err := tune.LoadState(c)
	if err != nil {
		return err
	}
	// блобы берёт blobs.lua Flowseal из bin\, поэтому годится только то, что там есть
	usable := func(line string) bool {
		s, err := strategy.Parse(line)
		return err == nil && len(engine.MissingBlobs(c, s)) == 0
	}
	pick := func(cat string) (strategy.Strategy, tune.Entry, error) {
		e, ok := st.Best(cat, c.ConfirmRounds, usable)
		if !ok {
			return strategy.Strategy{}, e, fmt.Errorf("%s: в рейтинге нет проверенной стратегии, сначала: ztune tune %s", cat, cat)
		}
		s, err := strategy.Parse(e.Strategy)
		return s, e, err
	}
	yt, ye, err := pick("youtube")
	if err != nil {
		return err
	}
	dc, de, err := pick("discord")
	if err != nil {
		return err
	}
	stamp := fmt.Sprintf("ztune %s, %s: YouTube %.2f, Discord %.2f", version, time.Now().Format("2006-01-02"), ye.Score, de.Score)
	text, err := winbat.Render(yt, dc, stamp)
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, []byte(text), 0o644); err != nil {
		return err
	}
	fmt.Printf("youtube %.2f (%d прогонов): %s\n", ye.Score, ye.Runs, ye.Strategy)
	fmt.Printf("discord %.2f (%d прогонов): %s\n", de.Score, de.Runs, de.Strategy)
	if ye.Score < 0.9 || de.Score < 0.9 {
		fmt.Println("!! оценка ниже 0.90: работать будет, но не всё. Стоит подобрать ещё (ztune tune <категория> --minutes 30)")
	}
	fmt.Println("записан", out)
	return nil
}
