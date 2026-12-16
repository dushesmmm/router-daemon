package probe

import (
	"regexp"
	"testing"
)

func TestSteamAssetRegexp(t *testing.T) {
	var asset string
	for _, x := range DefaultTargets() {
		if x.Name == "st-ugc" {
			asset = x.Asset
		}
	}
	re := regexp.MustCompile(asset)
	for in, want := range map[string]string{
		`src="https://images.steamusercontent.com/ugc/468/3D2C/?imw=200&amp;ima=fit"`: `https://images.steamusercontent.com/ugc/468/3D2C/?imw=200&amp;ima=fit`,
		`"preview":"https:\/\/images.steamusercontent.com\/ugc\/431\/C758\/"`:         `https:\/\/images.steamusercontent.com\/ugc\/431\/C758\/`,
	} {
		if got := re.FindString(in); got != want {
			t.Errorf("%s:\n got %s\nwant %s", in, got, want)
		}
	}
}
