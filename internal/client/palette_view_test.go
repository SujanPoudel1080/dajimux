package client

import (
	"strings"
	"testing"

	"github.com/SujanPoudel1080/dajimux/internal/config"
)

func TestPaletteOverlayRenderAndClear(t *testing.T) {
	overlay := NewPaletteOverlay()
	pal := NewPalette()

	rendered := overlay.Render(pal, 80, 24)
	if !strings.Contains(rendered, "Command Palette") {
		t.Fatalf("expected rendered overlay to contain 'Command Palette', got: %s", rendered)
	}

	clearSeq, ok := overlay.Clear()
	if !ok || clearSeq == "" {
		t.Fatalf("expected clear sequence to be returned after rendering")
	}

	// Second clear should return false because dimensions were reset
	_, ok2 := overlay.Clear()
	if ok2 {
		t.Fatalf("expected second clear to return false")
	}
}

func TestPaletteOverlayUsesThemeColours(t *testing.T) {
	const bg = "\033[48;5;17m"
	const selected = "\033[48;5;160m"

	overlay := NewPaletteOverlay()
	overlay.SetTheme(bg, selected)
	rendered := overlay.Render(NewPalette(), 80, 24)

	if !strings.Contains(rendered, bg) {
		t.Errorf("expected palette background %q in output", bg)
	}
	if !strings.Contains(rendered, selected) {
		t.Errorf("expected selected-row background %q in output", selected)
	}
	if strings.Contains(rendered, defaultPaletteBg) || strings.Contains(rendered, defaultPaletteSelectedBg) {
		t.Errorf("default palette colours should be replaced by the theme")
	}
}

func TestPaletteOverlayEmptyThemeKeepsDefaults(t *testing.T) {
	overlay := NewPaletteOverlay()
	overlay.SetTheme("", "")
	rendered := overlay.Render(NewPalette(), 80, 24)

	if !strings.Contains(rendered, defaultPaletteBg) || !strings.Contains(rendered, defaultPaletteSelectedBg) {
		t.Errorf("expected default palette colours when the theme is empty")
	}
}

func TestNewClientAppliesPaletteTheme(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Theme.PaletteBg = "\033[48;5;17m"
	cfg.Theme.PaletteSelectedBg = "\033[48;5;238m"

	c := NewClientWithConfig("/tmp/unused.sock", "main", cfg)
	if c.paletteView.bg != cfg.Theme.PaletteBg || c.paletteView.selectedBg != cfg.Theme.PaletteSelectedBg {
		t.Fatalf("palette theme not applied: bg=%q selected=%q", c.paletteView.bg, c.paletteView.selectedBg)
	}
}
