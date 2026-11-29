//go:build !linux

package service

func findS6ScanDirectory() string { return "/run/service" }
