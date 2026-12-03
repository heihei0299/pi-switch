package main

import (
	"bytes"
	"image/png"
	"testing"
)

func TestEmbeddedTrayIconIsAPNG(t *testing.T) {
	if len(trayIconPNG) == 0 {
		t.Fatal("tray icon is empty")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(trayIconPNG))
	if err != nil {
		t.Fatalf("tray icon is not a PNG: %v", err)
	}
	if cfg.Width < 16 || cfg.Height < 16 {
		t.Fatalf("tray icon is %dx%d, too small to show", cfg.Width, cfg.Height)
	}
}
