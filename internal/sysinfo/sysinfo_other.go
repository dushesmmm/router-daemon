//go:build !linux

package sysinfo

// Read на ПК ничего не снимает: админка там не нужна.
func (s *Sampler) Read() Info { return Info{} }
