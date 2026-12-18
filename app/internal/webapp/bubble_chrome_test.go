package webapp

import (
	"os"
	"strings"
	"testing"
)

func TestMentionPillsStayHighContrast(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	if strings.Contains(s, "rgba(127,127,127,.2)") {
		t.Fatal("mention pill still uses the low-contrast grey wash")
	}
	for _, want := range []string{
		".bubble .mention",
		"background: #fff",
		"color: #12151c",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("app.css missing %q", want)
		}
	}
}

func TestReactionBadgesFloatOnTheCorner(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	for _, want := range []string{
		".reactions { position: absolute;",
		".me .bubble > .reactions { right:",
		".them .bubble > .reactions { left:",
		".msg-row.has-reactions",
		"overflow: visible",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("app.css missing %q", want)
		}
	}
	js, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	body := string(js)
	for _, want := range []string{
		`row.classList.add("has-reactions")`,
		`action: removing ? "remove" : "add"`,
		`reactionIncludesMe`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
}
