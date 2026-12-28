package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"strings"
	"time"
)

// useRouterTZ ставит местное время из /etc/TZ. OpenWrt хранит там строку вида "MSK-3", а Go понимает только
// файлы zoneinfo: без пакета zoneinfo-* /etc/localtime ведёт в никуда, и всё шло по UTC, даже ночной подбор.
func useRouterTZ(tzFile, localtime string) {
	if _, set := os.LookupEnv("TZ"); set {
		return
	}
	if _, err := os.Stat(localtime); err == nil {
		return // Go прочитал его сам
	}
	b, err := os.ReadFile(tzFile)
	if err != nil {
		return
	}
	if loc := posixZone(strings.TrimSpace(string(b))); loc != nil {
		time.Local = loc
	}
}

// posixZone разбирает строку TZ, включая правила летнего времени. Сам разбор делает Go: такая же строка лежит в
// конце каждого файла zoneinfo, поэтому собираем пустой файл с нашей строкой. nil - строка не годится.
func posixZone(tz string) *time.Location {
	if tz == "" || strings.ContainsAny(tz, "\n\x00") {
		return nil
	}
	var f bytes.Buffer
	for range 2 { // блок версии 1 и такой же блок версии 2
		f.WriteString("TZif2")
		f.Write(make([]byte, 15))
		// isutcnt, isstdcnt, leapcnt, timecnt, typecnt, charcnt
		_ = binary.Write(&f, binary.BigEndian, []uint32{0, 0, 0, 0, 1, 4})
		f.Write(make([]byte, 6)) // один пояс: смещение 0
		f.WriteString("UTC\x00")
	}
	f.WriteString("\n" + tz + "\n")
	loc, err := time.LoadLocationFromTZData("Local", f.Bytes())
	if err != nil {
		return nil
	}
	return loc
}
