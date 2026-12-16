package update

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"ztune/internal/config"
	"ztune/internal/flowseal"
)

// FlowsealSeeds качает все general*.bat из репозитория Flowseal и сохраняет их TLS-стратегии
// как кандидатов для ночного подбора. Батники только разбираются, не запускаются.
// Возвращает число стратегий по всем категориям. При ошибке прежний файл остаётся.
func (cl *Client) FlowsealSeeds(ctx context.Context, c config.Config) (int, error) {
	b, err := cl.get(ctx, "https://api.github.com/repos/"+c.FlowsealRepo+"/contents/", 1<<20)
	if err != nil {
		return 0, err
	}
	var items []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(b, &items); err != nil {
		return 0, fmt.Errorf("список файлов Flowseal: %w", err)
	}
	parts := map[string]map[string][]flowseal.Seed{}
	var errs []string
	for _, it := range items {
		low := strings.ToLower(it.Name)
		if it.Type != "file" || !strings.HasPrefix(low, "general") || !strings.HasSuffix(low, ".bat") {
			continue
		}
		raw := "https://raw.githubusercontent.com/" + c.FlowsealRepo + "/main/" + url.PathEscape(it.Name)
		text, err := cl.get(ctx, raw, 256<<10)
		if err != nil {
			errs = append(errs, it.Name)
			continue
		}
		parts[it.Name] = flowseal.ParseBat(it.Name, string(text))
	}
	if len(parts) == 0 {
		return 0, fmt.Errorf("не скачался ни один general*.bat (%s)", strings.Join(errs, ", "))
	}
	f := flowseal.File{Updated: time.Now(), Seeds: flowseal.Merge(parts)}
	n := 0
	for _, ss := range f.Seeds {
		n += len(ss)
	}
	if n == 0 {
		return 0, fmt.Errorf("в %d батниках не нашлось стратегий nfqws2 (формат поменялся?)", len(parts))
	}
	out, _ := json.MarshalIndent(f, "", " ")
	if err := config.WriteFileAtomic(flowseal.Path(c.StateDir), out, 0o644); err != nil {
		return 0, err
	}
	if len(errs) > 0 {
		return n, fmt.Errorf("не скачались: %s", strings.Join(errs, ", "))
	}
	return n, nil
}
