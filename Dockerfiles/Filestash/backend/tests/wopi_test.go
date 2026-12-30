package plg_editor_wopi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mickael-kerjean/filestash/server/pkg/core"
)

func TestOfficeAction(t *testing.T) {
	// Collabora lists the toolbar-free preview after both normal actions.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<wopi-discovery><net-zone><app>
			<action name="edit" ext="docx" urlsrc="https://office.test/edit"/>
			<action name="view" ext="docx" urlsrc="https://office.test/view"/>
			<action name="interactivepreview" ext="docx" urlsrc="https://office.test/preview"/>
		</app></net-zone></wopi-discovery>`)
	}))
	defer server.Close()
	t.Setenv("OFFICE_URL", server.URL)

	for _, tc := range []struct {
		share core.Share
		want  string
	}{
		{core.Share{}, "edit"},
		{core.Share{Id: "reader", CanRead: true}, "view"},
		{core.Share{Id: "editor", CanRead: true, CanWrite: true}, "edit"},
	} {
		got, err := wopiDiscovery(&core.App{Share: tc.share}, "/Report.DOCX")
		if err != nil || !strings.HasPrefix(got, "https://office.test/"+tc.want+"?") {
			t.Fatalf("expected %s, got %q (%v)", tc.want, got, err)
		}
	}
}

func TestOfficeUnavailable(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	t.Setenv("OFFICE_URL", server.URL)

	rec := httptest.NewRecorder()
	IframeContentHandler(&core.App{}, rec, httptest.NewRequest("GET", "/api/wopi/iframe?path=/Report.docx", nil))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "Download") {
		t.Fatalf("expected download instructions, got %d %s", rec.Code, rec.Body)
	}
}
