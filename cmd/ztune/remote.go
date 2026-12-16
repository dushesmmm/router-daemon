package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ztune/internal/config"
)

// Если демон уже работает, команды, которые меняют состояние (tune, apply,
// rollback), идут через его API. Иначе у CLI и демона два разных состояния в
// памяти, и тот, кто сохранит последним, затрёт чужие стратегии.

func adminLocal(c config.Config) string {
	if c.AdminListen == "" {
		return ""
	}
	_, port, err := net.SplitHostPort(c.AdminListen)
	if err != nil {
		return ""
	}
	return "127.0.0.1:" + port
}

// daemonUp – отвечает ли админка демона на этой машине.
func daemonUp(c config.Config) bool {
	addr := adminLocal(c)
	if addr == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func daemonCall(ctx context.Context, c config.Config, method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+adminLocal(c)+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Ztune", "1")
	if c.AdminToken != "" {
		req.Header.Set("X-Token", c.AdminToken)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("демон: %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return b, nil
}

type daemonStatus struct {
	Busy     bool   `json:"busy"`
	BusyWhat string `json:"busy_what"`
	Report   string `json:"report"`
	Events   []struct {
		Time  time.Time `json:"time"`
		Level string    `json:"level"`
		Msg   string    `json:"msg"`
	} `json:"events"`
}

func remoteTune(ctx context.Context, c config.Config, cat string, minutes int) error {
	q := "?category=" + cat
	if minutes > 0 {
		q += "&minutes=" + strconv.Itoa(minutes)
	}
	if _, err := daemonCall(ctx, c, http.MethodPost, "/api/tune"+q, nil); err != nil {
		return err
	}
	fmt.Println("подбор запущен в демоне, жду конца (ход: logread -f -e ztune)")
	start := time.Now()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
		b, err := daemonCall(ctx, c, http.MethodGet, "/api/status", nil)
		if err != nil {
			return err
		}
		var st daemonStatus
		if err := json.Unmarshal(b, &st); err != nil {
			return err
		}
		if st.Busy {
			continue
		}
		for _, e := range st.Events {
			if e.Time.After(start) {
				fmt.Printf("%s [%s] %s\n", e.Time.Local().Format("15:04:05"), e.Level, e.Msg)
			}
		}
		if st.Report != "" {
			fmt.Println(st.Report)
		}
		return nil
	}
}

func remoteApply(ctx context.Context, c config.Config, cat, strat string) error {
	b, err := daemonCall(ctx, c, http.MethodPost, "/api/apply", map[string]string{"Category": cat, "Strategy": strat})
	if err == nil {
		fmt.Println(strings.TrimSpace(string(b)))
	}
	return err
}

func remoteRollback(ctx context.Context, c config.Config, cat string) error {
	b, err := daemonCall(ctx, c, http.MethodPost, "/api/rollback?category="+cat, nil)
	if err == nil {
		fmt.Println(strings.TrimSpace(string(b)))
	}
	return err
}
