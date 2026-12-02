package webapp

import (
	"os"
	"strings"
	"testing"
)

func TestReadReceiptSingleAvatar(t *testing.T) {
	b, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{"function dedupeReaders(", "dedupeReaders(readByNames(m))", `"read-one"`} {
		if !strings.Contains(s, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
}

func TestReadByAllIsNotAnAvatar(t *testing.T) {
	b, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`if (/^(all|everyone)$/i.test(r[1].trim())) return ["__all__"];`,
		`names[0] === "__all__"`,
		`if (everyoneRead) names = [];`,
		`statusIcon(everyoneRead || (names && names.length) ? "read" : kind)`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
	// The sentinel must not be passed to senderAvatar as a display name.
	if strings.Contains(s, `SenderName: "__all__"`) || strings.Contains(s, `SenderName:"__all__"`) {
		t.Fatal(`"__all__" is drawn as an avatar`)
	}
}

func TestComposerMentionChipHasNoClickOverlay(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	if strings.Contains(s, "compose-mention-layer") || strings.Contains(s, "compose-mention-pill") {
		t.Fatal("composer mention overlay would cover the box and eat clicks")
	}
	if !strings.Contains(s, ".compose-input .mention-chip") {
		t.Fatal("composer mention chip style missing")
	}
	js, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "renderComposerMentions") || strings.Contains(string(js), "compose-mention-layer") {
		t.Fatal("composer still draws a mention overlay")
	}
	box, err := os.ReadFile("static/composer.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`contenteditable", "false"`, `mention-chip`, `"\u00A0"`} {
		if !strings.Contains(string(box), want) {
			t.Errorf("composer.js missing %q", want)
		}
	}
}

func TestLocationCardWired(t *testing.T) {
	b, _ := os.ReadFile("static/app.js")
	for _, want := range []string{"function locationCard(", "locationInfo(text)", "Open in Maps"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %q", want)
		}
	}
}
