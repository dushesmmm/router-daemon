package strategy

// Seed – стартовая стратегия с пометкой, откуда она взята.
type Seed struct {
	Source string
	Line   string
}

// Seeds – проверенные людьми TLS-стратегии. С них ночной подбор начинает
// и их же мутирует. Блобы tls_google*, tls_4pda, stun2 – из набора Flowseal,
// fake_default_tls – встроенный в zapret2.
var Seeds = []Seed{
	// Flowseal general.bat, профиль Youtube
	{"flowseal-general-yt", "--payload=tls_client_hello --lua-desync=multisplit:pos=1:seqovl=681:seqovl_pattern=tls_google:ip_id=zero"},
	// Flowseal general.bat, Discord Media / Domain TLS
	{"flowseal-general-dc", "--payload=tls_client_hello --lua-desync=multisplit:pos=1:seqovl=681:seqovl_pattern=tls_google"},
	{"flowseal-general-tls", "--payload=tls_client_hello --lua-desync=multisplit:pos=1:seqovl=568:seqovl_pattern=tls_4pda"},
	// 23.12.2026, домены Cloudflare для Telegram: 25 ответов из 25, с seqovl=681 канал глохнет после первого
	{"telegram-md5", "--payload=tls_client_hello --lua-desync=hostfakesplit:host=ozon.ru:tcp_ts=-600000:tcp_md5:repeats=4"},
	// Flowseal general (ALT).bat, Youtube
	{"flowseal-alt-yt", "--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:tls_mod=rnd,dupsid,sni=www.google.com:tcp_ts=-600000:ip_id=zero:repeats=6 --lua-desync=fakedsplit:pos=1:tcp_ts=-600000:seqovl=620:nofake4:ip_id=zero:repeats=5"},
	// Flowseal general (ALT).bat, Discord Media
	{"flowseal-alt-dc", "--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:tls_mod=rnd,dupsid,sni=www.google.com:tcp_ts=-600000:ip_id=zero:repeats=5 --lua-desync=fakedsplit:pos=1:tcp_ts=-600000:nofake4:ip_id=zero:repeats=5"},
	// Flowseal general (ALT).bat, Domain TLS
	{"flowseal-alt-tls", "--payload=tls_client_hello --lua-desync=fake:blob=stun2:tcp_ts=-600000:repeats=6 --lua-desync=fake:blob=tls_google2:tcp_ts=-600000:repeats=6 --lua-desync=fakedsplit:tcp_ts=-600000:repeats=6"},
	// xkeen-nfqws2-combine, рабочий конфиг на 2026-11-01, Discord TCP
	{"kdn-2026-11-dc", "--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:tls_mod=rnd,dupsid,sni=www.google.com:tcp_ts=-600000 --lua-desync=multisplit:pos=1,midsld:seqovl=1:seqovl_pattern=tls_google:tcp_ts_up"},
	// xkeen-nfqws2-combine, рабочий конфиг на 2026-11-01, YouTube (блоб tls_clienthello заменён на tls_google)
	{"kdn-2026-11-yt", "--payload=tls_client_hello --lua-desync=fake:blob=tls_google:tls_mod=rnd,dupsid,sni=fonts.google.com:tcp_seq=10000 --lua-desync=multisplit:pos=1,midsld:seqovl=5:seqovl_pattern=tls_google:tcp_ts_up"},
	// примеры из blockcheck2 (zapret2)
	{"blockcheck-ts", "--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:tcp_ts=-1000"},
	{"blockcheck-md5", "--payload=tls_client_hello --lua-desync=fake:blob=0x00000000:tcp_md5:repeats=1 --lua-desync=fake:blob=fake_default_tls:tcp_md5:tls_mod=rnd,dupsid:repeats=1 --lua-desync=multisplit:pos=2"},
	// классика zapret
	{"classic-disorder", "--payload=tls_client_hello --lua-desync=multidisorder:pos=1,midsld"},
	{"classic-fake-disorder", "--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:ip_autottl=-1,3-20:repeats=6 --lua-desync=multidisorder:pos=1,midsld"},
	{"classic-fakeddisorder", "--payload=tls_client_hello --lua-desync=fakeddisorder:pos=midsld:tcp_md5"},
	{"classic-hostfakesplit", "--payload=tls_client_hello --lua-desync=hostfakesplit:midhost=midsld:tcp_ts=-1000:repeats=2"},
}

// SeedLine возвращает стартовую стратегию по имени источника ("" если нет).
func SeedLine(source string) string {
	for _, s := range Seeds {
		if s.Source == source {
			return s.Line
		}
	}
	return ""
}

// StartLine - с чего начинает дополнительная категория, пока подбор ничего не выбрал.
func StartLine(cat string) string {
	if cat == "telegram" {
		return SeedLine("telegram-md5")
	}
	return SeedLine("flowseal-general-tls")
}

// SeedStrategies разбирает встроенные стартовые стратегии.
func SeedStrategies() []Strategy {
	out := make([]Strategy, 0, len(Seeds))
	for _, s := range Seeds {
		out = append(out, MustParse(s.Line))
	}
	return out
}
