package update

import "testing"

// Эталон – вывод _dd() из tg-ws-proxy (proxy/config.py).
func TestDecodeCF(t *testing.T) {
	cases := map[string]string{
		"virkgj.com":         "pclead.co.uk",
		"dmohrsgmohcrwb.com": "pyatdesyatodin.co.uk",
		"zaftuzsftqdq.com":   "nothingthere.co.uk",
		"example.org":        "example.org",
	}
	for in, want := range cases {
		if got := DecodeCF(in); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
}

func TestCheckSHA(t *testing.T) {
	data := []byte("hello")
	sums := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824  a.tar.gz\n"
	if err := checkSHA(data, "a.tar.gz", sums); err != nil {
		t.Fatal(err)
	}
	if err := checkSHA([]byte("x"), "a.tar.gz", sums); err == nil {
		t.Fatal("не заметил подмену")
	}
}
