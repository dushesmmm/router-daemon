package sitefix

import (
	"fmt"
	"net/url"
)

var why = map[string]string{
	StageDNS:    "адрес не находился",
	StageTCP:    "адрес сервера закрыт",
	StageTLS:    "провайдер рвал связь по имени сайта",
	StageFreeze: "страница зависала на середине",
}

// Text - итог одной-двумя фразами для админки и бота.
func (r Report) Text() string {
	t := ""
	switch r.Way {
	case WayAsIs:
		t = r.Domain + " открывается, ничего включать не нужно."
	case WayBypass:
		t = r.Domain + " открыл через обход, без VPN. Было так: " + r.reason() + "."
	case WayVPN:
		t = r.Domain + " открыл через VPN. Было так: " + r.reason() + "."
	default:
		if r.Stage == StageRefused && !r.NoVPN {
			t = fmt.Sprintf("%s доступен, но на проверку отвечает отказом (код %d), и через VPN тоже. Так сайты часто встречают программы, в браузере он может открыться.", r.Domain, r.Code)
			break
		}
		t = r.Domain + " открыть не вышло: " + r.reason() + "."
		if r.NoVPN {
			t += " Обход не помог или тут бесполезен, нужен VPN, а он на роутере не настроен."
		} else {
			t += " Через VPN тоже не открывается. Возможно, лежит сам сайт или в адресе опечатка."
		}
	}
	if r.Busy && r.Way != WayBypass {
		t += " Обход не проверил: сейчас идёт подбор стратегий, попробуй позже."
	}
	if r.Captcha {
		t += " Сайт просит подтвердить, что ты не робот, это нормально, открой его в браузере."
	}
	if r.Way == WayBypass || r.Way == WayVPN {
		t += " Если он был открыт, обнови страницу, иногда нужно подождать минуту."
	}
	return t
}

func (r Report) reason() string {
	if r.Stage == StageRefused {
		return fmt.Sprintf("сайт отвечал отказом (код %d)", r.Code)
	}
	return why[r.Stage]
}

// ShareURL - готовая заявка «включить сайт по умолчанию» в репозитории проекта. Человек видит её текст
// и отправляет сам: роутер никому не сообщает, какие сайты у него открывают.
func (r Report) ShareURL() string {
	if r.Way != WayBypass && r.Way != WayVPN {
		return ""
	}
	how := "обход"
	if r.Way == WayVPN {
		how = "VPN"
	}
	q := url.Values{"title": {"Сайт в общий список: " + r.Domain},
		"body": {"Сайт: " + r.Domain + "\nПомогло: " + how + "\nБыло: " + r.reason() + "\n"}}
	return "https://github.com/dushesmmm/router-daemon/issues/new?" + q.Encode()
}
