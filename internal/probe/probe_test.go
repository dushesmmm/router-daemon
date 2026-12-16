package probe

import "testing"

func TestPinImageRegex(t *testing.T) {
	page := `<link href="https://i.pinimg.com/736x/e7/6a/f7/e76af72bde.jpg"> "url":"https:\/\/i.pinimg.com\/236x\/aa\/bb\/cc\/ff00.webp"`
	got := rePinImage.FindAllString(page, -1)
	if len(got) != 2 {
		t.Fatalf("нашёл %d: %q", len(got), got)
	}
}

func TestPickHosts(t *testing.T) {
	body := `"url":"https://rr1---sn-jvhnu5g-n8ve7.googlevideo.com/videoplayback?x" ` +
		`"url":"https://rr4---sn-jvhnu5g-n8ve7.googlevideo.com/videoplayback?y" ` +
		`"url":"https://rr2---sn-jvhnu5g-c35k.googlevideo.com/videoplayback?z"`
	got := pickHosts(reRRHost.FindAllString(body, -1), 3)
	want := []string{"rr1---sn-jvhnu5g-n8ve7.googlevideo.com", "rr2---sn-jvhnu5g-c35k.googlevideo.com"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("pickHosts = %v, хотел %v", got, want)
	}
}
