package update

// Встроенные списки. Хостлист nfqws2 захватывает домен и все его поддомены.

// YouTubeDomains – YouTube и то, без чего он не грузится.
var YouTubeDomains = []string{
	"youtube.com", "youtu.be", "youtube-nocookie.com", "youtubekids.com",
	"googlevideo.com", "ytimg.com", "ggpht.com", "youtubei.googleapis.com",
	"youtube.googleapis.com", "youtubeembeddedplayer.googleapis.com",
	"jnn-pa.googleapis.com", "yt3.googleusercontent.com", "wide-youtube.l.google.com",
	"youtube-ui.l.google.com", "yt-video-upload.l.google.com", "ytimg.l.google.com",
}

// DiscordDomains – Discord: сайт, API, CDN, медиа, gateway.
var DiscordDomains = []string{
	"discord.com", "discord.gg", "discord.app", "discord.co", "discord.dev", "discord.gift",
	"discord.gifts", "discord.media", "discord.new", "discord.store", "discord.status",
	"discordapp.com", "discordapp.net", "discordcdn.com", "discordstatus.com",
	"discord-activities.com", "discordactivities.com", "discordsays.com", "dis.gd",
	"discord-attachments-uploads-prd.storage.googleapis.com",
}

// PinterestDomains – Pinterest: сайты по странам, картинки, короткие ссылки.
var PinterestDomains = []string{
	"pinterest.com", "pinterest.ru", "pinterest.co.uk", "pinterest.de", "pinterest.fr", "pinterest.ca",
	"pinterest.com.au", "pinterest.jp", "pinterest.es", "pinterest.it", "pinterest.com.mx", "pinterest.at",
	"pinterest.ch", "pinterest.nz", "pinterest.ie", "pinterest.ph", "pinterest.cl", "pinterest.pt",
	"pinterest.se", "pinterest.dk", "pinterest.kr", "pinterest.info", "pinterest.net", "pinterest.engineering",
	"pinimg.com", "pin.it",
}

// InstagramDomains – Instagram: сайт, API, CDN картинок и видео.
var InstagramDomains = []string{
	"instagram.com", "cdninstagram.com", "ig.me", "igcdn.com", "instagr.am",
	"fbcdn.net", // часть картинок и видео Instagram идёт с CDN Facebook
}

// WhatsAppDomains – WhatsApp: веб-версия, медиа, статика.
var WhatsAppDomains = []string{
	"whatsapp.com", "whatsapp.net", "wa.me",
}

// SteamDomains - мастерская Steam: гайды, моды, превью (сами игры качаются с CDN, их не режут).
var SteamDomains = []string{
	"steamusercontent.com",
}

// ExtraLists – списки дополнительных категорий (engine.ExtraTLS): категория → домены.
var ExtraLists = map[string][]string{
	"instagram": InstagramDomains,
	"whatsapp":  WhatsAppDomains,
	"steam":     SteamDomains,
}

// TelegramDomains – WebSocket Telegram; к ним добавляются домены Cloudflare (CFDomains).
var TelegramDomains = []string{
	"web.telegram.org",
}
