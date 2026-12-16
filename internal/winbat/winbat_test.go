package winbat

import (
	"strings"
	"testing"

	"ztune/internal/strategy"
)

func TestRender(t *testing.T) {
	yt := strategy.MustParse("--payload=tls_client_hello --lua-desync=multisplit:pos=1,midsld:seqovl=5:seqovl_pattern=tls_google:tcp_ts_up")
	dc := strategy.MustParse("--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:tcp_ts=-1000 --lua-desync=multisplit:pos=1:seqovl=568:seqovl_pattern=tls_4pda")
	out, err := Render(yt, dc, "test")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "{{") {
		t.Fatal("остались подстановки")
	}
	if strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\n") {
		t.Fatal("переводы строк не CRLF")
	}
	want := "--hostlist=\"%LISTS%list-google.txt\" ^\r\n--payload=tls_client_hello ^\r\n--lua-desync=multisplit:pos=1,midsld:seqovl=5:seqovl_pattern=tls_google:tcp_ts_up ^\r\n--new ^"
	if !strings.Contains(out, want) {
		t.Fatalf("профиль YouTube собран не так:\n%s", out)
	}
	if n := strings.Count(out, "--lua-desync=fake:blob=fake_default_tls:tcp_ts=-1000 ^\r\n--lua-desync=multisplit:pos=1:seqovl=568"); n != 3 {
		t.Fatalf("стратегия Discord должна стоять в 3 профилях, а стоит в %d", n)
	}
	if _, err := Render(yt, dc, "кириллица"); err == nil {
		t.Fatal("подпись не ASCII должна отбиваться")
	}
}
