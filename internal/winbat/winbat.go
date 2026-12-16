// Package winbat собирает батник для Flowseal zapret-discord-youtube (winws2) из подобранных стратегий.
//
// Шаблон сделан из general.bat Flowseal 2.0.0: тот же запуск, списки и игровой фильтр, но профили
// YouTube, Discord Media и общего списка берут стратегии, которые ztune подобрал на этом ПК.
package winbat

import (
	_ "embed"
	"fmt"
	"strings"

	"ztune/internal/strategy"
)

//go:embed template.bat
var template string

// Render подставляет стратегии в шаблон. stamp: строка для комментария в начале файла
// (только ASCII: cmd читает начало файла до chcp в кодовой странице OEM).
// Discord-стратегия идёт и в общий список (Domain TLS, IP TLS), как в Flowseal.
func Render(youtube, discord strategy.Strategy, stamp string) (string, error) {
	yt, err := lines(youtube)
	if err != nil {
		return "", fmt.Errorf("youtube: %w", err)
	}
	dc, err := lines(discord)
	if err != nil {
		return "", fmt.Errorf("discord: %w", err)
	}
	for _, r := range stamp {
		if r > 127 {
			return "", fmt.Errorf("в подписи батника только ASCII")
		}
	}
	out := strings.NewReplacer(
		"{{STAMP}}", stamp,
		"{{YOUTUBE}}", yt,
		"{{DISCORD}}", dc,
		"{{GENERAL}}", dc,
	).Replace(template)
	return strings.ReplaceAll(strings.ReplaceAll(out, "\r\n", "\n"), "\n", "\r\n"), nil
}

// lines раскладывает аргументы стратегии по одному на строку с переносом cmd (" ^").
func lines(s strategy.Strategy) (string, error) {
	args := s.Args()
	if len(args) == 0 {
		return "", fmt.Errorf("пустая стратегия")
	}
	var b strings.Builder
	for i, a := range args {
		// эти символы cmd поймёт по-своему; в стратегиях их не бывает
		if strings.ContainsAny(a, "%^&|<>\"\r\n") {
			return "", fmt.Errorf("в аргументе %q символ, который ломает батник", a)
		}
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(a + " ^")
	}
	return b.String(), nil
}
