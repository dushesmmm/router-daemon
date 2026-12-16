package strategy

import (
	"math/rand"
	"strings"
	"testing"
)

func TestParseRoundTrip(t *testing.T) {
	for _, s := range Seeds {
		st, err := Parse(s.Line)
		if err != nil {
			t.Fatalf("%s: %v", s.Source, err)
		}
		if got := st.String(); got != s.Line {
			t.Errorf("%s: round trip\n got %s\nwant %s", s.Source, got, s.Line)
		}
	}
}

func TestParseValueWithEquals(t *testing.T) {
	st := MustParse("--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:tls_mod=rnd,dupsid,sni=www.google.com:tcp_ts=-600000")
	a := st.Steps[0].Actions[0]
	if v, _ := a.Get("tls_mod"); v != "rnd,dupsid,sni=www.google.com" {
		t.Fatalf("tls_mod=%q", v)
	}
	if !a.Has("tcp_ts") {
		t.Fatal("tcp_ts потерян")
	}
}

func TestParseFlowsealCaretsAndOpts(t *testing.T) {
	st, err := Parse(`--out-range=-n3 ^ --payload=all ^ --lua-desync=fake:blob=ACTIVE_GAME:repeats=12:payload=all`)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Steps) != 1 || st.Steps[0].Payload != "all" || st.Steps[0].Opts[0] != "--out-range=-n3" {
		t.Fatalf("steps=%+v", st.Steps)
	}
}

func TestSeedsValid(t *testing.T) {
	for _, s := range SeedStrategies() {
		if err := Validate(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

func TestGeneratorProducesValid(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	seeds := SeedStrategies()
	bad := 0
	for i := 0; i < 5000; i++ {
		var s Strategy
		switch i % 3 {
		case 0:
			s = Random(r)
		case 1:
			s = Mutate(r, seeds[r.Intn(len(seeds))])
		default:
			s = Crossover(r, seeds[r.Intn(len(seeds))], seeds[r.Intn(len(seeds))])
		}
		if err := Validate(s); err != nil {
			bad++
			continue
		}
		// собранная строка должна разбираться обратно в то же самое
		back, err := Parse(s.String())
		if err != nil || back.String() != s.String() {
			t.Fatalf("не разбирается обратно: %s (%v)", s, err)
		}
		if strings.Contains(s.String(), "::") {
			t.Fatalf("пустой параметр: %s", s)
		}
	}
	// генератор должен почти всегда выдавать валидное
	if bad > 250 {
		t.Fatalf("слишком много невалидных: %d из 5000", bad)
	}
}

func TestBlobs(t *testing.T) {
	st := MustParse("--payload=tls_client_hello --lua-desync=fake:blob=tls_google2:tcp_md5 --lua-desync=multisplit:pos=1:seqovl=568:seqovl_pattern=tls_4pda --lua-desync=fake:blob=0x00000000:tcp_md5")
	got := strings.Join(st.Blobs(), ",")
	if got != "tls_google2,tls_4pda" {
		t.Fatalf("blobs=%s", got)
	}
}

func TestNoTimestamps(t *testing.T) {
	ts := MustParse("--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:tcp_ts=-1000")
	both := MustParse("--payload=tls_client_hello --lua-desync=fake:blob=fake_default_tls:tcp_ts=-1000:tcp_md5")
	if Validate(ts) != nil {
		t.Fatal("с timestamps fake:tcp_ts допустим")
	}
	NoTimestamps = true
	defer func() { NoTimestamps = false }()
	if Validate(ts) == nil {
		t.Fatal("без timestamps fake с одной tcp_ts должен отбиваться")
	}
	if err := Validate(both); err != nil {
		t.Fatalf("tcp_ts вместе с tcp_md5 годится: %v", err)
	}
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 2000; i++ {
		a := Action{Func: "fake"}
		randFooling(r, &a)
		if !hasFooling(&a) {
			t.Fatalf("randFooling дал фейк без обманки: %s", a.String())
		}
	}
}
