// Package sysinfo – загрузка роутера для шапки админки: CPU, ОЗУ, работают ли службы.
package sysinfo

import "sync"

// Info – снимок состояния роутера. На ПК (не Linux) пустой.
type Info struct {
	CPU      float64         `json:"cpu"` // %, между двумя последними вызовами
	MemUsed  uint64          `json:"mem_used"`
	MemTotal uint64          `json:"mem_total"`
	Load     string          `json:"load,omitempty"`
	Uptime   float64         `json:"uptime,omitempty"` // секунд
	Procs    map[string]bool `json:"procs,omitempty"`  // nfqws2, sing-box: запущены ли
}

// Sampler считает CPU по разнице двух чтений /proc/stat.
type Sampler struct {
	mu          sync.Mutex
	idle, total uint64
}

// Watched – процессы, о которых показываем, живы ли они.
var Watched = []string{"nfqws2", "sing-box"}
