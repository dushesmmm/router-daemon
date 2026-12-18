package pins

import "testing"

func TestForSkipsDisabledCategories(t *testing.T) {
	has := func(gs []Group, domain string) bool {
		for _, g := range gs {
			if g.Domain == domain {
				return true
			}
		}
		return false
	}
	gs := For([]string{"youtube", "discord"})
	if has(gs, "steamusercontent.com") || has(gs, "cdninstagram.com") {
		t.Fatal("группы выключенных категорий попали в проверку")
	}
	if len(gs) == 0 || gs[0].Hosts[0] != "i.ytimg.com" {
		t.Fatal("группа ytimg должна быть всегда")
	}
	if !has(gs, "vercel.app") {
		t.Fatal("группа vercel.app должна быть всегда")
	}
	if !has(For([]string{"steam"}), "steamusercontent.com") {
		t.Fatal("нет группы steam при включённой категории")
	}
}
