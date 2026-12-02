package webapp

import (
	"os"
	"strings"
	"testing"
)

func TestFailedDeleteClientUsesLocalEndpoint(t *testing.T) {
	b, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`function canDeleteFailed(m)`,
		`function isOutgoingFailedStatus(status)`,
		`function isStaleSendingPlaceholder(m)`,
		`"/api/app/messages/delete-failed"`,
		`canDeleteFailed(x) ? "/api/app/messages/delete-failed" : "/api/app/messages/delete"`,
		`Delete this unsent message?`,
		`It didn't send. It's removed from this server.`,
		`"msg-delete-failed"`,
		`if (m.IsFromMe && !menuBlocked(m)) row.appendChild(mb);`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), "button.msg-delete-failed") {
		t.Error("app.css missing the failed-delete button style")
	}
}
