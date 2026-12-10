package webapp

import (
	"os"
	"strings"
	"testing"
)

// Car Mode drops its search box and uses a smaller go-to-newest button.
// Regular mode still opens the same search field from the header magnifier.
func TestCarModeSearchAndJumpButton(t *testing.T) {
	cssb, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(cssb)
	htmlb, err := os.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlb)

	if !strings.Contains(css, "html:not(.desk) .conv-search { display: none !important; }") {
		t.Fatal("Car Mode should hide the conversation search box")
	}
	for _, want := range []string{
		`html.desk body.search-open .conv-search, html.desk body.searching .conv-search { display: block; }`,
		`id="searchBtn"`,
		`id="convSearch"`,
	} {
		if !strings.Contains(css, want) && !strings.Contains(html, want) {
			t.Errorf("regular-mode search missing %q", want)
		}
	}
	if strings.Contains(css, "width: 128px; height: 128px") && strings.Contains(css, "html.car .jump-newest") {
		// The 128px pair must not be the car jump button. Details avatar may still be 128px.
		jump := css[strings.Index(css, "html.car .jump-newest"):]
		if strings.Contains(jump[:120], "128px") {
			t.Fatal("car jump button is still 128px")
		}
	}
	jump := css[strings.Index(css, "html.car .jump-newest"):]
	head := jump
	if len(head) > 220 {
		head = head[:220]
	}
	if !strings.Contains(head, "width: 96px; height: 96px") {
		t.Fatalf("car jump button size: %s", head)
	}
	icon := jump[strings.Index(jump, "html.car .jump-newest svg"):]
	if len(icon) > 80 {
		icon = icon[:80]
	}
	if !strings.Contains(icon, "width: 48px; height: 48px") {
		t.Fatalf("car jump icon size: %s", icon)
	}
	if !strings.Contains(jump[:400], "left: calc(16px + env(safe-area-inset-left, 0px) / var(--z, 1))") {
		t.Fatal("car jump button should stay at the bottom-left inset")
	}
	// Desktop size is unchanged.
	if !strings.Contains(css, "html.desk .jump-newest { width: 48px; height: 48px; }") {
		t.Fatal("desk jump button size changed")
	}
}
