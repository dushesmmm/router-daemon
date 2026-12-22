package main

import (
	"context"
	"fmt"
	"time"

	"ztune/internal/config"
	"ztune/internal/sitefix"
	"ztune/internal/vpnsites"
)

// cmdSite - «сайт не открывается» из консоли.
func cmdSite(ctx context.Context, c config.Config, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("нужна ссылка: ztune site https://example.com [all|vpn|lan]")
	}
	scope := vpnsites.All
	if len(args) > 1 {
		scope = args[1]
	}
	env, err := loadEnv(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	r, err := sitefix.New(env, vpnsites.New(c.StateDir, c.ListDir)).Fix(ctx, args[0], scope)
	if err != nil {
		return err
	}
	fmt.Println(r.Text())
	for _, n := range r.Near {
		fmt.Println("не открывается и нужен странице:", n.URL)
	}
	return nil
}
